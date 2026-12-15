package acp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/tool"
	"github.com/sonnes/gopi/pkg/tool/askquestion"
)

// otherSuffix ends the key of a text field that holds the free answer
// of the choice field with the key before it, such as q1_other for q1.
const otherSuffix = "_other"

// multiSeparator joins the labels of a multi-select answer, as
// [askquestion.ViaApprover] says.
const multiSeparator = ", "

// The tool results of a question call that has no answer of the person.
const (
	skippedText    = "the person skipped the question"
	unreadableText = "gopi cannot show the form of the agent as a question"
)

// headerFormat is the header of the question at a 1-based position of
// a form.
const headerFormat = "Question %d"

// The counts of the options of a question, as [askquestion] has them.
const (
	minOptions = 2
	maxOptions = 4
)

// The JSON types of a form field that gopi reads.
const (
	fieldString = "string"
	fieldArray  = "array"
)

// formQuestion is one question of a form: a choice field, with its
// _other field if the form has one.
type formQuestion struct {
	askquestion.Question
	// key is the key of the choice field.
	key string
	// otherKey is the key of the text field of the free answer, or "".
	otherKey string
	// options are the values of the options, in the order of the
	// options of the question.
	values []string
	// required reports that the form needs an answer to the question.
	required bool
}

// elicit answers the form m of the agent with the approve function, as
// a call of ask_user_question with the tool call ID of the form. It
// asks in each mode of gopi, because only a person answers a question.
// A Deny rule that matches the call declines it. run is the context of
// the turn that got m, or nil if no turn was active.
//
// A form that gopi cannot read, a form of the mode url, a deny, an
// error, and a config with no approve function answer decline. A form
// with no turn, or a turn that ends before the answer, gets cancel.
// The answer becomes the tool result of the question call, because the
// agent ends the call with no output.
func (c *conn) elicit(run context.Context, m message) {
	var p elicitParams
	_ = json.Unmarshal(m.Params, &p)
	ctx, cancel := c.approveCtx(run)
	defer cancel()
	if ctx.Err() != nil {
		c.answerForm(m.ID, elicitResult{Action: actionCancel})
		return
	}
	questions, err := formQuestions(p)
	if err != nil {
		c.keepAnswer(ctx, p.ToolCallID, errorResult(unreadableText))
		c.answerForm(m.ID, elicitResult{Action: actionDecline})
		return
	}
	content, answers, err := c.askForm(ctx, p, questions)
	switch {
	case ctx.Err() != nil:
		c.answerForm(m.ID, elicitResult{Action: actionCancel})
		return
	case err != nil || len(content) == 0:
		c.keepAnswer(ctx, p.ToolCallID, errorResult(skippedText))
		c.answerForm(m.ID, elicitResult{Action: actionDecline})
		return
	}
	c.keepAnswer(ctx, p.ToolCallID, answerResult(answers))
	c.answerForm(m.ID, elicitResult{
		Action:  actionAccept,
		Content: content,
	})
}

// askForm asks the approve function about questions. It returns the
// content of the form and the answers of the person. A deny, a Deny
// rule, and no approve function give no content.
func (c *conn) askForm(ctx context.Context, p elicitParams, questions []formQuestion) (map[string]any, []askquestion.Answer, error) {
	if c.approve == nil {
		return nil, nil, nil
	}
	input := askquestion.Input{}
	for _, q := range questions {
		input.Questions = append(input.Questions, q.Question)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, nil, err
	}
	call := ai.ToolCall{
		ID:    p.ToolCallID,
		Name:  tool.AskUserQuestion,
		Input: raw,
	}
	match, _, err := permission.Rules{Deny: c.deny}.Check(call, c.dir)
	if err != nil || match == permission.DenyMatch {
		return nil, nil, err
	}
	d, err := c.approve(ctx, agent.ApprovalRequest{
		Call:   call,
		Reason: p.Message,
		Safety: true,
	})
	if err != nil || !d.Allow || d.Input == nil {
		return nil, nil, err
	}
	given, err := givenAnswers(d.Input)
	if err != nil {
		return nil, nil, err
	}
	return formContent(questions, given)
}

// givenAnswers reads the answers that [askquestion.WithAnswers] wrote in
// input: the answer of each question, by the text of the question.
func givenAnswers(input json.RawMessage) (map[string]string, error) {
	var in struct {
		Answers map[string]string `json:"answers"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, fmt.Errorf("acp: the answers of the form: %w", err)
	}
	return in.Answers, nil
}

// formQuestions returns the questions of the form p. Each choice field
// is a question. A text field <key>_other of a choice field <key> is
// the free answer of that question. Another field, a form of the mode
// url, a form with no question, a form with more questions than
// [askquestion.MaxQuestions], and two questions with the same text
// fail, because the person could not answer the form.
func formQuestions(p elicitParams) ([]formQuestion, error) {
	if p.Mode != "" && p.Mode != elicitForm {
		return nil, fmt.Errorf("acp: a form of the mode %q", p.Mode)
	}
	var schema formSchema
	if err := json.Unmarshal(p.RequestedSchema, &schema); err != nil {
		return nil, fmt.Errorf("acp: the schema of the form: %w", err)
	}
	keys, err := fieldKeys(p.RequestedSchema)
	if err != nil {
		return nil, err
	}
	var questions []formQuestion
	for _, key := range keys {
		f := schema.Properties[key]
		base, isOther := strings.CutSuffix(key, otherSuffix)
		if isOther && f.Type == fieldString && isChoice(schema.Properties[base]) {
			continue
		}
		q, ok := choiceQuestion(key, f, len(questions))
		if !ok {
			return nil, fmt.Errorf("acp: the field %q of the form is not a choice", key)
		}
		if other, ok := schema.Properties[key+otherSuffix]; ok && other.Type == fieldString {
			q.otherKey = key + otherSuffix
		}
		questions = append(questions, q)
	}
	if len(questions) == 0 || len(questions) > askquestion.MaxQuestions {
		return nil, fmt.Errorf("acp: a form with %d questions", len(questions))
	}
	texts := make(map[string]bool, len(questions))
	for _, q := range questions {
		if texts[q.Question.Question] {
			return nil, fmt.Errorf("acp: two questions of the form are %q", q.Question.Question)
		}
		texts[q.Question.Question] = true
	}
	for _, key := range schema.Required {
		i := slices.IndexFunc(questions, func(q formQuestion) bool {
			return q.key == key || q.otherKey == key
		})
		if i < 0 {
			return nil, fmt.Errorf("acp: the required field %q of the form is not a choice", key)
		}
		questions[i].required = true
	}
	return questions, nil
}

// fieldKeys returns the keys of the properties of the schema raw, in
// the order of the JSON.
func fieldKeys(raw json.RawMessage) ([]string, error) {
	var schema struct {
		Properties json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, fmt.Errorf("acp: the schema of the form: %w", err)
	}
	if len(schema.Properties) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(schema.Properties))
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("acp: the fields of the form: %w", err)
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("acp: the fields of the form: %w", err)
		}
		key, ok := tok.(string)
		if !ok {
			return nil, fmt.Errorf("acp: the fields of the form are not an object")
		}
		keys = append(keys, key)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, fmt.Errorf("acp: the field %q of the form: %w", key, err)
		}
	}
	return keys, nil
}

// isChoice reports whether f is a choice field: a string with options,
// or an array with options in its items.
func isChoice(f formField) bool {
	_, ok := choiceQuestion("", f, 0)
	return ok
}

// choiceQuestion returns the question of the choice field f with the
// key key, or false if f is not a choice field. index is the position
// of the question in the form. The question is the title of f, or its
// description, or its key. The header is "Question <n>", because a host
// shows the header as the label of the question, and a key such as q1
// tells a person nothing.
func choiceQuestion(key string, f formField, index int) (formQuestion, bool) {
	multi := f.Type == fieldArray
	options := f
	if multi {
		if f.Items == nil {
			return formQuestion{}, false
		}
		options = *f.Items
	} else if f.Type != fieldString {
		return formQuestion{}, false
	}
	labels, values := choices(options)
	if !validLabels(labels) {
		return formQuestion{}, false
	}
	text := cmp.Or(f.Title, f.Description, key)
	header := fmt.Sprintf(headerFormat, index+1)
	q := formQuestion{
		Question: askquestion.Question{
			Header:      header,
			Question:    text,
			MultiSelect: multi,
		},
		key:    key,
		values: values,
	}
	for _, label := range labels {
		q.Options = append(q.Options, askquestion.Option{Label: label})
	}
	return q, true
}

// choices returns the labels and the values of the options of f, from
// oneOf, anyOf, or enum. An option with no title has its value as its
// label.
func choices(f formField) ([]string, []string) {
	opts := f.OneOf
	if len(opts) == 0 {
		opts = f.AnyOf
	}
	if len(opts) == 0 {
		for _, v := range f.Enum {
			opts = append(opts, formOption{Const: v})
		}
	}
	var labels, values []string
	for _, o := range opts {
		labels = append(labels, cmp.Or(o.Title, o.Const))
		values = append(values, o.Const)
	}
	return labels, values
}

// validLabels reports whether labels follow the rules of a question of
// [askquestion]: 2 to 4 options, each with its own label. A person picks
// an option by its label, so two equal labels would map to one value.
func validLabels(labels []string) bool {
	if len(labels) < minOptions || len(labels) > maxOptions {
		return false
	}
	seen := make(map[string]bool, len(labels))
	for _, l := range labels {
		if l == "" || seen[l] {
			return false
		}
		seen[l] = true
	}
	return true
}

// formContent returns the content of the form from the answers of the
// person, by the text of each question, and the answer of each
// question that has one. A picked label becomes the value of its
// option. Other text becomes the free answer, in the _other field of
// the question. An answer that has text and no _other field, and a
// required question with no answer, fail.
func formContent(questions []formQuestion, given map[string]string) (map[string]any, []askquestion.Answer, error) {
	content := map[string]any{}
	var answers []askquestion.Answer
	for _, q := range questions {
		answer, ok := given[q.Question.Question]
		if !ok && q.required {
			return nil, nil, fmt.Errorf("acp: no answer to the required question %q", q.Question.Question)
		}
		if !ok {
			continue
		}
		picked, free := q.pick(answer)
		if free != "" && q.otherKey == "" {
			return nil, nil, fmt.Errorf("acp: the answer %q of %q is not an option", free, q.Question.Question)
		}
		if free != "" {
			content[q.otherKey] = free
		}
		switch {
		case q.MultiSelect && len(picked) > 0:
			content[q.key] = picked
		case len(picked) > 0:
			content[q.key] = picked[0]
		}
		answers = append(answers, askquestion.Answer{
			Header: q.Header,
			Answer: answer,
		})
	}
	return content, answers, nil
}

// pick returns the values of the options that answer picks, and the
// rest of answer as free text. A multi-select answer joins its labels
// with [multiSeparator]. A label can hold the separator too, so pick
// reads the parts of a multi-select answer from the left, and joins the
// most parts that make a label.
func (q formQuestion) pick(answer string) ([]string, string) {
	if !q.MultiSelect {
		i := q.option(answer)
		if i < 0 {
			return nil, answer
		}
		return []string{q.values[i]}, ""
	}
	parts := strings.Split(answer, multiSeparator)
	var picked, free []string
	for start := 0; start < len(parts); {
		end, i := q.longestLabel(parts, start)
		if i < 0 {
			free = append(free, parts[start])
			start++
			continue
		}
		picked = append(picked, q.values[i])
		start = end
	}
	return picked, strings.Join(free, multiSeparator)
}

// longestLabel returns the end of the most parts from start that join
// to a label, and the index of its option, or -1 if no label starts at
// start.
func (q formQuestion) longestLabel(parts []string, start int) (int, int) {
	for end := len(parts); end > start; end-- {
		label := strings.Join(parts[start:end], multiSeparator)
		if i := q.option(label); i >= 0 {
			return end, i
		}
	}
	return start, -1
}

// option returns the index of the option with label, or -1.
func (q formQuestion) option(label string) int {
	return slices.IndexFunc(q.Options, func(o askquestion.Option) bool {
		return o.Label == label
	})
}

// answerResult returns the tool result of a question call with the
// answers of the person, in the output of [askquestion].
func answerResult(answers []askquestion.Answer) ai.ToolResult {
	payload, err := json.Marshal(askquestion.Output{Answers: answers})
	if err != nil {
		return errorResult(skippedText)
	}
	return ai.ToolResult{
		Content: []ai.Content{ai.Text{Text: string(payload)}},
	}
}

// errorResult returns an error result with text.
func errorResult(text string) ai.ToolResult {
	return ai.ToolResult{
		Content: []ai.Content{ai.Text{Text: text}},
		IsError: true,
	}
}

// answerForm sends res as the answer to the form with the request id.
func (c *conn) answerForm(id json.RawMessage, res elicitResult) {
	// A failed write means that the process is gone. The reader sees the
	// end of stdout next.
	_ = c.write(response{
		JSONRPC: jsonrpcVersion,
		ID:      id,
		Result:  res,
	})
}

// keepAnswer keeps the result of the question call id until the turn
// ends the call. A form with no call keeps nothing. ctx is the context
// of the question. When it has ended, the turn has ended or ends now,
// and keepAnswer keeps nothing. The turn ends its context before it
// forgets the answers, so a late answer never stays after the turn.
func (c *conn) keepAnswer(ctx context.Context, id string, result ai.ToolResult) {
	if id == "" {
		return
	}
	c.callsMu.Lock()
	defer c.callsMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	c.answers[id] = result
}

// takeAnswer returns and forgets the result of the question call id, or
// false if no form of the call has an answer.
func (c *conn) takeAnswer(id string) (ai.ToolResult, bool) {
	c.callsMu.Lock()
	defer c.callsMu.Unlock()
	result, ok := c.answers[id]
	delete(c.answers, id)
	return result, ok
}
