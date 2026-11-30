package harness_test

import (
	"context"
	"regexp"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/harness"
	"github.com/sonnes/gopi/pkg/internal/resolve"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

var reviewer = def.Agent{
	Name:        "reviewer",
	Description: "Review a diff.",
	Prompt:      "You review code.",
}

var agentID = regexp.MustCompile(`agent_id: (\S+)`)

// childID returns the agent id in the text of the result of an agent call.
func childID(t *testing.T, m ai.Message) string {
	t.Helper()
	match := agentID.FindStringSubmatch(m.Text())
	require.Len(t, match, 2, "the result names the agent: %s", m.Text())
	return match[1]
}

// childConfig returns c for the child session that the tool result m
// names. It has no Spec, so the child keeps its model.
func childConfig(t *testing.T, c agent.Config, m ai.Message) agent.Config {
	t.Helper()
	c.SessionID = childID(t, m)
	c.Spec = ""
	return c
}

// agentHarness returns a harness with the agent tool and the model
// script p.
func agentHarness(p *script) *harness.Harness {
	return harness.New(with(base(p), agentTool)...)
}

// agentConfig returns the config of the session s1 of a test over store,
// with the subagents agents.
func agentConfig(t *testing.T, store session.Storer, agents ...def.Agent) agent.Config {
	t.Helper()
	c := config(t)
	c.Store = store
	c.Defs = def.Set{Agents: agents}
	return c
}

func TestAgentToolRunsTheSubagentInAChildSession(t *testing.T) {
	ctx := context.Background()
	store := session.NewMemoryStore()
	p := &script{responses: []ai.Message{
		callTool("c1", "agent", `{"agent":"reviewer","prompt":"Review auth.go"}`),
		reply("2 problems"),
		reply("done"),
	}}
	h := agentHarness(p)
	c := agentConfig(t, store, reviewer)

	a := start(t, h, c)
	run(t, a, "fix it")

	result := toolResult(t, a)
	assert.False(t, result.IsError)
	assert.Contains(t, result.Text(), "2 problems")
	assert.Contains(t, result.Text(), "<usage>total_tokens: 15, tool_uses: 0, duration_ms: ")
	id := childID(t, result)
	assert.NoError(t, uuid.Validate(id), "the child has a UUID")

	snap, err := store.Load(ctx, id)
	require.NoError(t, err)
	parent, ok, err := agent.Parent.Read(snap)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, agent.ParentRef{SessionID: "s1", ToolCallID: "c1"}, parent)

	c.SessionID = id
	c.Spec = ""
	child := start(t, h, c)
	assert.Equal(t, "You review code.", section(child, resolve.AgentSection))
	assert.NotContains(t, toolNames(child), "agent", "a child cannot start a subagent")
}

func TestAgentToolListsTheSubagents(t *testing.T) {
	p := &script{responses: []ai.Message{reply("hi")}}
	a, err := agentHarness(p).New(context.Background(), agentConfig(t, nil, reviewer))
	require.NoError(t, err)
	run(t, a, "hello")

	assert.Contains(t, section(a, "agents"), "- reviewer: Review a diff.")
	assert.Contains(t, toolNames(a), "agent")
}

func TestAgentToolResumesAChild(t *testing.T) {
	store := session.NewMemoryStore()
	p := &script{responses: []ai.Message{
		callTool("c1", "agent", `{"agent":"reviewer","prompt":"first"}`),
		reply("one"),
		reply("ok"),
	}}
	h := agentHarness(p)
	c := agentConfig(t, store, reviewer)
	a := start(t, h, c)
	run(t, a, "go")
	id := childID(t, toolResult(t, a))

	p.responses = []ai.Message{
		callTool("c2", "agent", `{"agent":"reviewer","prompt":"second","resume":"`+id+`"}`),
		reply("two"),
		reply("ok"),
	}
	run(t, a, "again")

	c.SessionID = id
	c.Spec = ""
	child := start(t, h, c)
	var inputs []string
	for _, m := range child.Log().Messages() {
		if m.Role == ai.RoleUser {
			inputs = append(inputs, m.Text())
		}
	}
	assert.Equal(t, []string{"first", "second"}, inputs)
}

func TestAgentToolResumesOnlyItsOwnChild(t *testing.T) {
	store := session.NewMemoryStore()
	p := &script{responses: []ai.Message{
		callTool("c1", "agent", `{"agent":"reviewer","prompt":"first"}`),
		reply("one"),
		reply("ok"),
	}}
	h := agentHarness(p)
	c := agentConfig(t, store, reviewer)
	otherConfig := c
	otherConfig.SessionID = "s2"
	other := start(t, h, otherConfig)
	run(t, other, "go")
	id := childID(t, toolResult(t, other))

	p.responses = []ai.Message{
		callTool("c2", "agent", `{"agent":"reviewer","prompt":"second","resume":"`+id+`"}`),
		reply("ok"),
	}
	a := start(t, h, c)
	run(t, a, "go")

	result := toolResult(t, a)
	assert.True(t, result.IsError)
	assert.Contains(t, result.Text(), "is not a subagent of this session")
}

func TestAgentToolErrors(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"unknown agent", `{"agent":"nope","prompt":"x"}`, "reviewer"},
		{"no prompt", `{"agent":"reviewer"}`, "prompt"},
		{"resume of another session", `{"agent":"reviewer","prompt":"x","resume":"s2.reviewer-abcdef"}`, "s2.reviewer-abcdef"},
		{"bad input", `{"agent":1}`, "input"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &script{responses: []ai.Message{
				callTool("c1", "agent", tt.input),
				reply("done"),
			}}
			a := start(t, agentHarness(p), agentConfig(t, session.NewMemoryStore(), reviewer))
			run(t, a, "go")

			result := toolResult(t, a)
			assert.True(t, result.IsError)
			assert.Contains(t, result.Text(), tt.want)
		})
	}
}

func TestAgentToolGivesTheChildOnlyItsTools(t *testing.T) {
	other := tool.New("other", func(_ context.Context, in echoInput) (string, error) {
		return in.S, nil
	}, tool.Description("Another tool."))
	limited := reviewer
	limited.Tools = []string{"echo"}
	p := &script{responses: []ai.Message{
		callTool("c1", "agent", `{"agent":"reviewer","prompt":"go"}`),
		reply("done"),
		reply("ok"),
	}}
	store := session.NewMemoryStore()
	h := harness.New(with(base(p), agentTool,
		harness.Toolset(harness.Tools(echo, other)),
	)...)
	c := agentConfig(t, store, limited)

	a := start(t, h, c)
	run(t, a, "go")

	child := start(t, h, childConfig(t, c, toolResult(t, a)))
	assert.Equal(t, []string{"echo"}, toolNames(child))
}

func TestAgentToolKeepsAToolWithContent(t *testing.T) {
	other := tool.New("other", func(_ context.Context, in echoInput) (string, error) {
		return in.S, nil
	}, tool.Description("Another tool."))
	limited := reviewer
	limited.Tools = []string{"echo(hi *)", "other"}
	limited.DisallowedTools = []string{"other"}
	p := &script{responses: []ai.Message{
		callTool("c1", "agent", `{"agent":"reviewer","prompt":"go"}`),
		reply("done"),
		reply("ok"),
	}}
	store := session.NewMemoryStore()
	h := harness.New(with(base(p), agentTool,
		harness.Toolset(harness.Tools(echo, other)),
	)...)
	c := agentConfig(t, store, limited)

	a := start(t, h, c)
	run(t, a, "go")

	child := start(t, h, childConfig(t, c, toolResult(t, a)))
	assert.Equal(t, []string{"echo"}, toolNames(child))
}

func TestAgentToolRunsTheChildOnItsModel(t *testing.T) {
	tests := []struct {
		name  string
		model string
		want  string
	}{
		{"inherit", "inherit", "one"},
		{"no model", "", "one"},
		{"a spec", "fake/two", "two"},
		{"a bare id", "two", "two"},
		{"an unknown alias", "opus", "one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sub := reviewer
			sub.Model = tt.model
			p := &script{responses: []ai.Message{
				callTool("c1", "agent", `{"agent":"reviewer","prompt":"go"}`),
				reply("done"),
				reply("ok"),
			}}
			a := start(t, agentHarness(p), agentConfig(t, session.NewMemoryStore(), sub))
			run(t, a, "go")

			assert.Equal(t, []string{"one", tt.want, "one"}, p.called())
		})
	}
}

// TestAgentToolChildModelWithADriver checks that a driver of the same model
// ID does not change the model of a child.
func TestAgentToolChildModelWithADriver(t *testing.T) {
	sub := reviewer
	sub.Model = "two"
	p := &script{responses: []ai.Message{
		callTool("c1", "agent", `{"agent":"reviewer","prompt":"go"}`),
		reply("done"),
		reply("ok"),
	}}
	cat := newCatalog(p)
	cat.RegisterDriver("cli", harness.New(), ai.Model{ID: "two"})
	h := harness.New(with(base(p), agentTool,
		harness.Catalog(cat),
	)...)

	a, err := h.New(context.Background(), agentConfig(t, nil, sub))
	require.NoError(t, err)
	run(t, a, "go")

	assert.Equal(t, []string{"one", "two", "one"}, p.called())
}

// TestAgentToolFailsOnAnAmbiguousModel checks that a child with a model that
// two providers serve does not run on the model of its parent.
func TestAgentToolFailsOnAnAmbiguousModel(t *testing.T) {
	sub := reviewer
	sub.Model = "two"
	p := &script{responses: []ai.Message{
		callTool("c1", "agent", `{"agent":"reviewer","prompt":"go"}`),
		reply("ok"),
	}}
	cat := newCatalog(p)
	cat.RegisterTextProvider("other", p, ai.Model{ID: "two"})
	h := harness.New(with(base(p), agentTool,
		harness.Catalog(cat),
	)...)

	a, err := h.New(context.Background(), agentConfig(t, nil, sub))
	require.NoError(t, err)
	run(t, a, "go")

	result := toolResult(t, a)
	assert.True(t, result.IsError)
	assert.Contains(t, result.Text(), `ambiguous model "two"`)
	assert.Equal(t, []string{"one", "one"}, p.called(), "no child runs")
}

func TestAgentToolSendsTheChildOnTheParentStream(t *testing.T) {
	ctx := context.Background()
	p := &script{responses: []ai.Message{
		callTool("c1", "agent", `{"agent":"reviewer","description":"Review auth","prompt":"go"}`),
		reply("done"),
		reply("ok"),
	}}
	a := start(t, agentHarness(p), agentConfig(t, session.NewMemoryStore(), reviewer))

	var (
		start  agent.EventSubagentStart
		end    agent.EventSubagentEnd
		events []agent.Event
	)
	s := a.Run(ctx, session.Text("go"))
	for e, err := range s.Events() {
		require.NoError(t, err)
		switch e := e.(type) {
		case agent.EventSubagentStart:
			start = e
		case agent.EventSubagent:
			events = append(events, e.Event)
		case agent.EventSubagentEnd:
			end = e
		}
	}
	_, err := s.Wait()
	require.NoError(t, err)

	id := childID(t, toolResult(t, a))
	assert.Equal(t, agent.EventSubagentStart{
		ToolCallID: "c1",
		SessionID:  id,
		Name:       "reviewer",
		Title:      "Review auth",
		Prompt:     "go",
		Model:      start.Model,
	}, start)
	assert.NotEmpty(t, start.Model, "the start names the model of the child")
	require.NotEmpty(t, events)
	assert.IsType(t, agent.EventAgentStart{}, events[0], "the run of the child is wrapped whole")
	assert.IsType(t, agent.EventAgentEnd{}, events[len(events)-1])
	assert.Equal(t, agent.EventSubagentEnd{
		ToolCallID: "c1",
		SessionID:  id,
		Status:     agent.SubagentCompleted,
		Text:       "done",
	}, end)
}

func TestAgentToolOfAnUnsavedAgentCannotResume(t *testing.T) {
	p := &script{responses: []ai.Message{
		callTool("c1", "agent", `{"agent":"reviewer","prompt":"go"}`),
		reply("done"),
		callTool("c2", "agent", `{"agent":"reviewer","prompt":"go","resume":"x"}`),
		reply("ok"),
	}}
	a, err := agentHarness(p).New(context.Background(), agentConfig(t, nil, reviewer))
	require.NoError(t, err)
	run(t, a, "go")

	var results []ai.Message
	for _, m := range a.Log().Messages() {
		if m.Role == ai.RoleToolResult {
			results = append(results, m)
		}
	}
	require.Len(t, results, 2)
	assert.False(t, results[0].IsError)
	assert.Contains(t, results[0].Text(), "done")
	assert.True(t, results[1].IsError)
}

func TestASubagentStartsUnderOnly(t *testing.T) {
	store := session.NewMemoryStore()
	p := &script{responses: []ai.Message{
		callTool("c1", "agent", `{"agent":"echoer","prompt":"go"}`),
		reply("echoed"),
		reply("done"),
	}}
	echoer := def.Agent{
		Name:        "echoer",
		Description: "Echo.",
		Tools:       []string{"echo"},
	}
	h := harness.New(with(base(p), agentTool,
		harness.Toolset(harness.Tools(echo, otherTool)),
	)...)
	c := agentConfig(t, store, echoer)
	c.ToolNames = []string{"echo", "other", "agent"}

	a := start(t, h, c)
	run(t, a, "go")

	result := toolResult(t, a)
	assert.False(t, result.IsError, result.Text())
	assert.Contains(t, result.Text(), "echoed")
}

var otherTool = tool.Func("other", func(context.Context, ai.ToolCall) (ai.ToolResult, error) {
	return ai.ToolResult{}, nil
})

func TestASubagentFileWithAnUnknownToolFails(t *testing.T) {
	p := &script{responses: []ai.Message{
		callTool("c1", "agent", `{"agent":"echoer","prompt":"go"}`),
		reply("done"),
	}}
	echoer := def.Agent{
		Name:        "echoer",
		Description: "Echo.",
		Tools:       []string{"echo", "ech0"},
	}
	h := harness.New(with(base(p), agentTool,
		harness.Toolset(harness.Tools(echo)),
	)...)

	a := start(t, h, agentConfig(t, session.NewMemoryStore(), echoer))
	run(t, a, "go")

	result := toolResult(t, a)
	assert.True(t, result.IsError)
	assert.Contains(t, result.Text(), `"ech0" is not in the tool list`)
}

func TestADenyRuleOfTheFileOfASubagentBlocksAMatchingCall(t *testing.T) {
	type bashInput struct {
		Command string `json:"command"`
	}
	var ran []string
	bash := tool.New(tool.Bash, func(_ context.Context, in bashInput) (string, error) {
		ran = append(ran, in.Command)
		return "ok", nil
	}, tool.Description("Run a command."))
	p := &script{responses: []ai.Message{
		callTool("c1", "agent", `{"agent":"pusher","prompt":"push"}`),
		callTool("c2", tool.Bash, `{"command":"git push origin main"}`),
		callTool("c3", tool.Bash, `{"command":"git status"}`),
		reply("child done"),
		reply("done"),
	}}
	h := harness.New(with(base(p), agentTool, harness.Toolset(harness.Tools(bash)))...)
	pusher := def.Agent{
		Name:            "pusher",
		Description:     "Push.",
		DisallowedTools: []string{"Bash(git push *)"},
	}
	c := agentConfig(t, session.NewMemoryStore(), pusher)
	c.Mode = permission.Bypass

	run(t, start(t, h, c), "go")

	assert.Equal(t, []string{"git status"}, ran, "the policy of the subagent denies git push, also in bypass mode")
}
