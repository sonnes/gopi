package def

import (
	"context"
	"fmt"
	"slices"
)

// Source gives definitions. A [Set] is a source of definitions in code,
// [Dir] and [FS] give a source of a folder, and [Layers] merges
// sources. The harness calls Load each time that it assembles an agent,
// so an edit reaches the next agent. A slow source must cache on its
// own.
type Source interface {
	Load(ctx context.Context) (Set, error)
}

// Set holds the instructions, the skills, and the agents of a source.
type Set struct {
	// Instructions holds the instruction texts, in order.
	Instructions []Instruction
	// Skills holds the skills, in the order that the model sees them.
	Skills []Skill
	// Agents holds the agents.
	Agents []Agent
	// Errors holds a [*FileError] for each file that did not parse. The
	// other files of the source still load.
	Errors []error
}

// Instruction is the text of one instruction file, such as AGENTS.md.
type Instruction struct {
	// Path is the place of the file, as the source shows it to the
	// model.
	Path string
	// Text is the content of the file.
	Text string
}

// Load returns a deep copy of s, so a caller can change the copy. A Set
// is then a source of definitions in code. The support files of a
// skill are shared, because an [io/fs.FS] is read only.
func (s Set) Load(context.Context) (Set, error) {
	out := Set{
		Instructions: slices.Clone(s.Instructions),
		Skills:       slices.Clone(s.Skills),
		Agents:       slices.Clone(s.Agents),
		Errors:       slices.Clone(s.Errors),
	}
	for i := range out.Skills {
		out.Skills[i] = out.Skills[i].clone()
	}
	for i := range out.Agents {
		out.Agents[i] = out.Agents[i].clone()
	}
	return out, nil
}

// Skill returns the last skill with the name, and reports whether it
// exists.
func (s Set) Skill(name string) (Skill, bool) {
	for _, v := range slices.Backward(s.Skills) {
		if v.Name == name {
			return v, true
		}
	}
	return Skill{}, false
}

// Agent returns the last agent with the name, and reports whether it
// exists.
func (s Set) Agent(name string) (Agent, bool) {
	for _, v := range slices.Backward(s.Agents) {
		if v.Name == name {
			return v, true
		}
	}
	return Agent{}, false
}

// Layers returns a source that loads each source in order and merges
// the sets. A caller lists the sources lowest first. The rule is the
// same for agents and skills: a later item wins by name, and the
// earlier item goes. The instructions and the errors of each source
// follow those of the sources before it. An error of a source fails
// the load.
func Layers(sources ...Source) Source {
	return layers(sources)
}

// layers is the source that [Layers] returns.
type layers []Source

func (l layers) Load(ctx context.Context) (Set, error) {
	var out Set
	for i, src := range l {
		set, err := src.Load(ctx)
		if err != nil {
			return Set{}, fmt.Errorf("def: source %d (%T): %w", i, src, err)
		}
		out.Instructions = append(out.Instructions, set.Instructions...)
		out.Skills = append(out.Skills, set.Skills...)
		out.Agents = append(out.Agents, set.Agents...)
		out.Errors = append(out.Errors, set.Errors...)
	}
	out.Skills = laterWins(out.Skills, func(s Skill) string { return s.Name })
	out.Agents = laterWins(out.Agents, func(a Agent) string { return a.Name })
	return out, nil
}

// laterWins returns items without each item that a later item with the
// same name replaces. The kept items keep their order.
func laterWins[T any](items []T, name func(T) string) []T {
	last := make(map[string]int, len(items))
	for i, item := range items {
		last[name(item)] = i
	}
	var out []T
	for i, item := range items {
		if last[name(item)] == i {
			out = append(out, item)
		}
	}
	return out
}
