import type { LanguageDescription } from '@codemirror/language'
import { languages } from '@codemirror/language-data'

type VariableValueType = {
  id: string
  label: string
  search: string
  language?: LanguageDescription
}

export const variableValueTypes: VariableValueType[] = [
  { id: 'text', label: '纯文本（Text）', search: '纯文本 text plain' },
  { id: 'ssh', label: 'SSH 命令', search: 'ssh 远程命令', language: languages.find(item => item.name === 'Shell') },
  ...languages.map(language => ({
    id: language.name.toLowerCase(),
    label: language.name,
    search: [language.name, ...language.alias, ...language.extensions.map(extension => '.' + extension)].join(' ').toLowerCase(),
    language,
  })),
]
