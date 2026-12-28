package toolkind

import "strings"

type Class uint8

const (
	ClassOther Class = iota
	ClassCommand
	ClassRead
	ClassEdit
	ClassSearch
	ClassWebSearch
	ClassWebFetch
	ClassPlan
	ClassCount
)

type toolTitlePrefix struct {
	prefix string
	class  Class
}

// toolKindTitles splits a shared tool category by title prefix before falling
// back to ClassTable (for example, ACP reports both WebSearch and WebFetch
// under kind "fetch").
var toolKindTitles = map[string][]toolTitlePrefix{
	"fetch": {
		{prefix: `search "`, class: ClassWebSearch},
		{prefix: "web search", class: ClassWebSearch},
		{prefix: "websearch", class: ClassWebSearch},
		{prefix: "web_search", class: ClassWebSearch},
	},
	"search": {
		{prefix: "web search", class: ClassWebSearch},
		{prefix: "websearch", class: ClassWebSearch},
		{prefix: "web_search", class: ClassWebSearch},
	},
}

// Single classification table shared across Category and Name lookups.
var ClassTable = map[string]Class{
	// Command execution
	"execute":  ClassCommand,
	"shell":    ClassCommand,
	"bash":     ClassCommand,
	"exec":     ClassCommand,
	"command":  ClassCommand,
	"run":      ClassCommand,
	"terminal": ClassCommand,

	// File reads
	"read":      ClassRead,
	"read_file": ClassRead,
	"readfile":  ClassRead,
	"view":      ClassRead,
	"view_file": ClassRead,
	"file_read": ClassRead,
	"open_file": ClassRead,
	"cat":       ClassRead,

	// File edits / writes
	"edit":               ClassEdit,
	"write":              ClassEdit,
	"edit_file":          ClassEdit,
	"write_file":         ClassEdit,
	"writefile":          ClassEdit,
	"patch":              ClassEdit,
	"apply_patch":        ClassEdit,
	"str_replace":        ClassEdit,
	"str_replace_editor": ClassEdit,
	"multiedit":          ClassEdit,
	"multi_edit":         ClassEdit,
	"notebookedit":       ClassEdit,
	"notebook_edit":      ClassEdit,
	"create_file":        ClassEdit,
	"delete_file":        ClassEdit,
	"delete":             ClassEdit,
	"move":               ClassEdit,
	"file_edit":          ClassEdit,
	"file_write":         ClassEdit,

	// Search / listing
	"search":                ClassSearch,
	"grep":                  ClassSearch,
	"glob":                  ClassSearch,
	"find":                  ClassSearch,
	"rg":                    ClassSearch,
	"ripgrep":               ClassSearch,
	"ls":                    ClassSearch,
	"list_dir":              ClassSearch,
	"grep_search":           ClassSearch,
	"find_files":            ClassSearch,
	"find_by_name":          ClassSearch,
	"code_search":           ClassSearch,
	"shoal_sessions_search": ClassSearch,

	// Web search
	"websearch":  ClassWebSearch,
	"web_search": ClassWebSearch,

	// Web fetch
	"fetch":     ClassWebFetch,
	"webfetch":  ClassWebFetch,
	"web_fetch": ClassWebFetch,
	"open_url":  ClassWebFetch,
	"read_url":  ClassWebFetch,

	// Plan updates
	"todo_write":  ClassPlan,
	"todowrite":   ClassPlan,
	"update_plan": ClassPlan,
	"plan":        ClassPlan,
	"write_plan":  ClassPlan,
}

// Classify maps a tool call to a user-facing phase bucket: an explicit Command
// always counts as command execution; otherwise Category title-prefix rules and
// Category are checked before Name.
func Classify(category, rawName, command string) Class {
	if strings.TrimSpace(command) != "" {
		return ClassCommand
	}
	cat := strings.ToLower(strings.TrimSpace(category))
	name := strings.ToLower(strings.TrimSpace(rawName))
	for _, rule := range toolKindTitles[cat] {
		if strings.HasPrefix(name, rule.prefix) {
			return rule.class
		}
	}
	if cls := ClassTable[cat]; cls != ClassOther {
		return cls
	}
	return ClassTable[name]
}
