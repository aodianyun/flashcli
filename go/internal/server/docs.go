package server

import (
	"html"
	"sort"
	"strings"
)

// renderOpenAPIDocs builds /docs directly from the embedded openapi.yaml. The
// route table is not hand-maintained, so a contract change cannot leave the
// console listing a stale path or method. Schemas and full examples stay in the
// authoritative /openapi.yaml, which the page links to.
func renderOpenAPIDocs() string {
	title := "FlashServer API"
	version := ""
	lines := strings.Split(string(openapiDoc), "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "title:") && title == "FlashServer API" {
			title = strings.TrimSpace(strings.TrimPrefix(trimmed, "title:"))
		}
		if strings.HasPrefix(trimmed, "version:") && version == "" {
			version = strings.TrimSpace(strings.TrimPrefix(trimmed, "version:"))
			_ = i
		}
	}

	type operation struct {
		method, path, summary, description string
	}
	var ops []operation
	var current operation
	path := ""
	method := ""
	inPaths := false
	flush := func() {
		if current.method != "" && current.path != "" {
			ops = append(ops, current)
		}
		current = operation{path: path}
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if line == "paths:" {
			inPaths = true
			continue
		}
		if !inPaths {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			break
		}
		if strings.HasPrefix(line, "  /") && strings.HasSuffix(strings.TrimSpace(line), ":") {
			flush()
			path = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line), ":"))
			method = ""
			current = operation{path: path}
			continue
		}
		if path == "" {
			continue
		}
		if strings.HasPrefix(line, "    ") && !strings.HasPrefix(line, "      ") {
			candidate := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line), ":"))
			switch candidate {
			case "get", "post", "put", "delete", "patch", "head", "options":
				flush()
				method = candidate
				current = operation{path: path, method: method}
			}
			continue
		}
		if method == "" {
			continue
		}
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "summary:"):
			current.summary = strings.TrimSpace(strings.TrimPrefix(trimmed, "summary:"))
		case strings.HasPrefix(trimmed, "description:"):
			// Take the first non-empty paragraph so the page stays concise.
			for j := i + 1; j < len(lines); j++ {
				next := strings.TrimSpace(lines[j])
				if next == "" {
					continue
				}
				if strings.HasPrefix(next, "summary:") || strings.HasPrefix(next, "parameters:") ||
					strings.HasPrefix(next, "responses:") || strings.HasPrefix(next, "requestBody:") {
					break
				}
				current.description = next
				break
			}
		}
	}
	flush()
	sort.SliceStable(ops, func(i, j int) bool {
		if ops[i].path == ops[j].path {
			return ops[i].method < ops[j].method
		}
		return ops[i].path < ops[j].path
	})

	var b strings.Builder
	b.WriteString(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>`)
	b.WriteString(html.EscapeString(title))
	b.WriteString(`</title>
<style>
:root{color-scheme:light dark;--bg:#f7f8fa;--panel:#fff;--text:#202124;--muted:#5f6368;--line:#e3e5e8;--accent:#1a73e8;--get:#1a73e8;--post:#188038}
@media(prefers-color-scheme:dark){:root{--bg:#1e1e1e;--panel:#252526;--text:#ccc;--muted:#999;--line:#3c3c3c;--accent:#3794ff;--get:#3794ff;--post:#4ec9b0}}
body{margin:0;background:var(--bg);color:var(--text);font:14px/1.6 "Segoe UI","Microsoft YaHei",system-ui,sans-serif}
main{max-width:1100px;margin:0 auto;padding:32px 24px 80px}h1{margin:0 0 4px;font-size:24px}
.sub{color:var(--muted);margin-bottom:20px}table{width:100%;border-collapse:collapse;background:var(--panel);border:1px solid var(--line);border-radius:8px;overflow:hidden}
th,td{text-align:left;vertical-align:top;padding:9px 12px;border-bottom:1px solid var(--line)}th{background:var(--bg);color:var(--muted);font-size:12px}
tr:last-child td{border-bottom:0}.m{font:11px/1.6 ui-monospace,Consolas,monospace;font-weight:700;text-transform:uppercase;color:var(--get);white-space:nowrap}
.m.post,.m.put,.m.patch{color:var(--post)}code{font-family:ui-monospace,Consolas,monospace;font-size:12.5px}.desc{color:var(--muted);font-size:12.5px;margin-top:3px}
a{color:var(--accent)}.note{background:var(--panel);border:1px solid var(--line);border-radius:8px;padding:12px 14px;margin:16px 0;color:var(--muted)}
</style>
</head><body><main>
<h1>`)
	b.WriteString(html.EscapeString(title))
	b.WriteString(`</h1>
<div class="sub">Generated from the authoritative `)
	b.WriteString(`<a href="/openapi.yaml">openapi.yaml</a>`)
	if version != "" {
		b.WriteString(` · contract version `)
		b.WriteString(html.EscapeString(version))
	}
	b.WriteString(`</div>
<div class="note">This page is generated at request time from <code>openapi.yaml</code>; paths, methods, and summaries cannot drift. Schemas, parameters, request bodies, and response examples are in the raw contract. <a href="/openapi.yaml">Open openapi.yaml</a></div>
<table><tr><th>Method</th><th>Path</th><th>Summary</th></tr>`)
	for _, op := range ops {
		b.WriteString("<tr><td class=\"m ")
		b.WriteString(strings.ToLower(op.method))
		b.WriteString("\">")
		b.WriteString(html.EscapeString(strings.ToUpper(op.method)))
		b.WriteString("</td><td><code>")
		b.WriteString(html.EscapeString(op.path))
		b.WriteString("</code>")
		if op.summary != "" {
			b.WriteString("<div class=\"desc\">")
			b.WriteString(html.EscapeString(op.summary))
			b.WriteString("</div>")
		} else if op.description != "" {
			b.WriteString("<div class=\"desc\">")
			b.WriteString(html.EscapeString(op.description))
			b.WriteString("</div>")
		}
		b.WriteString("</td><td>")
		b.WriteString(html.EscapeString(op.summary))
		b.WriteString("</td></tr>")
	}
	b.WriteString("</table></main></body></html>")
	return b.String()
}

func docsGeneratedBytes() []byte {
	return []byte(renderOpenAPIDocs())
}
