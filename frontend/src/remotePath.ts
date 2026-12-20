// Agent paths and SFTP paths use slash separators on the wire. Only Windows
// Agents with host paths enabled expose drive letters under the virtual /.
export function remotePathText(path: string, windows: boolean) {
  if (!windows || !/^\/[a-z]:($|\/)/i.test(path)) return path
  const drivePath = path.slice(1).replaceAll('/', '\\')
  return drivePath.length === 2 ? drivePath + '\\' : drivePath
}

export function remoteDirectory(input: string, current: string, windows: boolean) {
  let path = input
  if (windows) {
    path = path.replaceAll('\\', '/')
    if (path.startsWith('//')) throw new Error('请输入本机盘符路径，暂不支持 UNC 路径')
    if (/^[a-z]:($|\/)/i.test(path)) path = '/' + path[0].toUpperCase() + path.slice(1)
  }
  if (path === '~' || !path) return '.'
  if (path.startsWith('~/')) return path.slice(2) || '.'
  if (!current || path.startsWith('/')) return path
  return current === '/' ? '/' + path : current + '/' + path
}
