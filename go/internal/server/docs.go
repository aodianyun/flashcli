package server

// renderOpenAPIDocs serves the embedded Swagger UI page. The page loads the
// authoritative /openapi.yaml at runtime, so parameters, request bodies,
// schemas, and responses are always rendered from the single contract instead
// of a hand-maintained route list.
func renderOpenAPIDocs() string {
	return docsPage
}

const docsPage = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>FlashServer API</title>
<link rel="stylesheet" href="/ui/swagger/swagger-ui.css">
<style>
  :root { color-scheme: light dark; }
  body { margin: 0; background: #fafafa; }
  .flashcli-bar {
    display: flex; gap: 16px; align-items: center; padding: 10px 16px;
    border-bottom: 1px solid rgba(0, 0, 0, .08);
    font: 13px/1.4 system-ui, "Segoe UI", "Microsoft YaHei", sans-serif;
  }
  .flashcli-bar strong { font-size: 14px; }
  .flashcli-bar .spacer { flex: 1; }
  .flashcli-bar a { color: #1a73e8; text-decoration: none; }
  .flashcli-bar a:hover { text-decoration: underline; }
  @media (prefers-color-scheme: dark) {
    body { background: #1b1b1b; }
    .flashcli-bar { border-color: rgba(255, 255, 255, .12); color: #ddd; }
    .flashcli-bar a { color: #6cb6ff; }
  }
</style>
</head>
<body>
<div class="flashcli-bar">
  <strong>FlashServer API</strong>
  <span>实时渲染 <a href="/openapi.yaml">openapi.yaml</a></span>
  <span class="spacer"></span>
  <a href="/">本地控制台</a>
</div>
<div id="swagger-ui"></div>
<script src="/ui/swagger/swagger-ui-bundle.js"></script>
<script>
  window.ui = SwaggerUIBundle({
    url: "/openapi.yaml",
    dom_id: "#swagger-ui",
    deepLinking: true,
    displayRequestDuration: true,
    filter: true,
    persistAuthorization: true,
    presets: [SwaggerUIBundle.presets.apis],
    layout: "BaseLayout",
  });
</script>
</body>
</html>
`

func docsGeneratedBytes() []byte {
	return []byte(renderOpenAPIDocs())
}
