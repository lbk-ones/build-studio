// Match CodeMirror's Mod bindings. Ctrl+Space uses literal Ctrl on every OS.
const mac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)
export const mod = mac ? '⌘' : 'Ctrl'
export const alt = mac ? 'Option' : 'Alt'

export function shortcutTitle(label: string, ...keys: string[]) {
  return label + ' (' + [mod, ...keys].join(' + ') + ')'
}
