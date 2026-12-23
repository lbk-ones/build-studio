import * as formatters from 'sql-formatter'
import registry from '../../../internal/dbdrivers/templates.json' with { type: 'json' }

export function dialectKeywords() {
  const words: Record<string, readonly string[]> = {}
  for (const [id, syntax] of Object.entries(registry.dialects)) {
    const key = ('formatter' in syntax ? syntax.formatter : id) as formatters.SqlLanguage
    words[key] = formatters[key].tokenizerOptions.reservedKeywords ?? []
  }
  return words
}
