package spec

import (
	"strings"
	"text/template"
)

// tmplData is what {{.Port}} / {{.Instance}} resolve to in app args.
type tmplData struct {
	Port     int
	Instance int
}

// ExpandArgs substitutes {{.Port}} and {{.Instance}} in args at spawn time,
// for apps that cannot read the PORT env var. Args without "{{" pass through
// verbatim — the command after -- is otherwise opaque (AGENTS.md).
func ExpandArgs(args []string, port, instance int) ([]string, error) {
	out := make([]string, len(args))
	data := tmplData{Port: port, Instance: instance}
	for i, a := range args {
		if !strings.Contains(a, "{{") {
			out[i] = a
			continue
		}
		t, err := template.New("arg").Parse(a)
		if err != nil {
			return nil, err
		}
		var b strings.Builder
		if err := t.Execute(&b, data); err != nil {
			return nil, err
		}
		out[i] = b.String()
	}
	return out, nil
}
