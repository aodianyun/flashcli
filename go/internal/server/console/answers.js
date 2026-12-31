import { MarkdownIt } from './vendor/markdown-it.js'
import { tr } from './i18n.js'

// Remote answers are untrusted. Never load model-supplied images or parse HTML.
const answerParser = new MarkdownIt({ html: false, breaks: true, linkify: false, maxNesting: 24 })
answerParser.validateLink = (href) => /^https?:\/\//i.test(href)
answerParser.renderer.rules.image = (tokens, i) => answerParser.utils.escapeHtml(tokens[i].content)
answerParser.renderer.rules.link_open = (tokens, i, options, env, renderer) => {
  tokens[i].attrSet('target', '_blank')
  tokens[i].attrSet('rel', 'noopener noreferrer nofollow')
  return renderer.renderToken(tokens, i, options)
}
answerParser.renderer.rules.table_open = () => '<div class="answer-table" tabindex="0"><table>'
answerParser.renderer.rules.table_close = () => '</table></div>'
// Ignore arbitrary info strings and keep whitespace in fenced code and arithmetic.
answerParser.renderer.rules.fence = (tokens, i) =>
  '<pre><code>' + answerParser.utils.escapeHtml(tokens[i].content) + '</code></pre>'

export function formatAnswer(text) {
  try {
    if (text.length <= 65536) return answerParser.render(text)
  } catch {
    // A malformed response must not prevent the next test.
  }
  return '<pre>' + answerParser.utils.escapeHtml(text) + '</pre>'
}

// The bridge accepts alternating user/assistant messages only. Apply the style
// just to the current wire message, never to saved questions or embeddings.
export function testQuestion(text, concise) {
  return concise ? text + '\n\n' + tr('请用提问的语言简洁回答，先给结论。简单计算只给结果，除非我明确要求解释。') : text
}
