import { readFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import { createRenderer, markRaw } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'

// Compile the client templates, including Vue's event modifiers, without a
// browser. Nested database components run through the same compiler.
export async function databaseComponent(t, name, mocks = {}) {
  const root = fileURLToPath(new URL('../', import.meta.url))
  const server = await createServer({
    root, configFile: false, logLevel: 'silent',
    ssr: { noExternal: Object.keys(mocks) },
    server: { middlewareMode: true, hmr: false, watch: null }, optimizeDeps: { noDiscovery: true },
    plugins: [{
      name: 'database-client', enforce: 'pre',
      async resolveId(id, importer) {
        if (Object.hasOwn(mocks, id)) return '\0mock:' + id
        if (!id.endsWith('.vue')) return
        const source = await this.resolve(id, importer, { skipSelf: true })
        return source?.id.replace(/\.vue$/, '.test.ts')
      },
      async load(id) {
        if (id.startsWith('\0mock:')) return mocks[id.slice(6)]
        if (!id.endsWith('.test.ts')) return
        const filename = id.replace(/\.test\.ts$/, '.vue')
        const { descriptor } = parse(await readFile(filename, 'utf8'), { filename })
        return compileScript(descriptor, { id: name, inlineTemplate: true }).content
      },
    }],
  })
  t.after(() => server.close())
  return (await server.ssrLoadModule('/src/database/' + name + '.vue')).default
}

export function mountClient(t, render, configure) {
  let focus
  const node = type => markRaw({
    type, props: {}, childNodes: [], clientWidth: 800, scrollWidth: 800, scrollLeft: 0, scrolled: false,
    get children() { return this.childNodes.filter(el => !el.type.startsWith('#')) },
    get options() { return this.children.filter(el => el.type === 'option') },
    focus() { focus = this }, scrollIntoView() { this.scrolled = true },
    addEventListener() {}, contains(el) { return el === this || this.children.some(child => child.contains(el)) },
    querySelector(selector) {
      const name = selector.includes('aria-selected') ? 'aria-selected' : 'data-current'
      return all(this).find(el => el.props[name] === true)
    },
  })
  const root = node('root')
  function all(el = root) { return [el, ...el.childNodes.flatMap(all)] }
  const renderer = createRenderer({
    createElement: node, createText: text => Object.assign(node('#text'), { text }), createComment: () => node('#comment'),
    setText(el, text) { el.text = text }, setElementText(el, text) { el.text = text },
    patchProp(el, key, _, value) { el.props[key] = value },
    parentNode: el => el.parent, nextSibling: el => el.parent?.childNodes[el.parent.childNodes.indexOf(el) + 1],
    insert(el, parent, before) {
      const index = before ? parent.childNodes.indexOf(before) : parent.childNodes.length
      parent.childNodes.splice(index, 0, el)
      el.parent = parent
    },
    remove(el) { el.parent.childNodes.splice(el.parent.childNodes.indexOf(el), 1) },
  })
  const app = renderer.createApp(render)
  configure?.(app)
  t.after(() => app.unmount())
  app.mount(root)
  const find = cls => all().find(el => el.props.class?.split(' ').includes(cls))
  const role = role => all().filter(el => el.props.role === role)
  return { find, role, focused: () => focus, all }
}
