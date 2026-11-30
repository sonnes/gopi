// Package def holds the file format of the definitions that an agent
// runs with: the agents, the skills, and the instruction texts. A
// [Source] gives them as a [Set]. [Dir] and [FS] read a folder, and
// [Layers] merges sources, lowest first:
//
//	defs := def.Layers(
//		def.Dir("user", filepath.Join(home, ".claude")),
//		def.Dir("project", filepath.Join(repo, ".claude")),
//	)
//
// The package does not import the harness, the agent loop, or the
// providers. A program then needs only this package to give
// definitions from a folder, a database, or code.
//
// A file starts with YAML frontmatter between two --- lines. The
// readers parse it as Claude Code and Codex do:
//
//   - If the YAML is not valid, the reader quotes each simple
//     "key: value" line that holds a special YAML character, and
//     parses one more time.
//   - A boolean is true or false, or the text "true" or "false" in any
//     case.
//   - A list of tools or names is a YAML list, or text that the reader
//     splits on commas and white space. The reader does not split
//     inside parentheses, so "Bash(git push *), Read" is two tools.
//   - A key that no field takes goes to the Extra field with its parsed
//     value.
//
// A caller must obey these rules:
//
//   - A [Set] is a source of definitions in code. Give it to [Layers]
//     with the other sources, at the position where it must win or
//     lose.
//   - The fields keep the values as the file writes them. The harness
//     maps them, for example [Agent.Model] to a model and
//     [Agent.PermissionMode] to a permission mode.
//   - A caller reads a key of [Extra] with [Extra.Read].
//   - Give a folder on disk with [Dir], or to [FS] as the FS of an
//     [os.Root], not as [os.DirFS]. See [Dir].
//   - A folder that does not exist gives nothing. A home folder or a
//     project folder is often absent, and that is not an error.
//   - A file that does not parse, such as a SKILL.md with no
//     description, goes to [Set.Errors], and the other files still
//     load. One typo must not stop every session. A file that cannot be
//     read fails the load, because a fix to the text cannot correct it.
package def
