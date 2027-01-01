import { execFileSync } from 'node:child_process'
import { copyFileSync, existsSync, mkdirSync, readFileSync, readdirSync, realpathSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'

const [, , pkg, dotnet] = process.argv
const json = file => JSON.parse(readFileSync(file, 'utf8'))
const go = (...args) => execFileSync('go', args, { encoding: 'utf8' }).trim()
const out = join(pkg, 'notices')
mkdirSync(out)
const index = []
function include(source, name) {
  copyFileSync(source, join(out, name))
  index.push(name)
}

const build = JSON.parse(go('version', '-m', '-json', join(pkg, 'omform')))
const root = go('env', 'GOROOT')
const license = join(root, 'LICENSE')
include(existsSync(license) ? license : join(root, '../LICENSE'), build.GoVersion + '-LICENSE')
for (const dep of build.Deps) {
  if (dep.Replace) throw Error('Review replacement for ' + dep.Path)
  const dir = go('list', '-m', '-f', '{{.Dir}}', dep.Path)
  if (!dir) throw Error('Missing module ' + dep.Path)
  include(join(dir, 'LICENSE'), dep.Path.replaceAll('/', '_') + '-' + dep.Version + '-LICENSE')
}

const sdk = dirname(realpathSync(dotnet))
for (const file of ['LICENSE.txt', 'ThirdPartyNotices.txt']) include(join(sdk, file), 'dotnet-' + file)
const folders = Object.keys(json('engines/roslyn/obj/project.assets.json').packageFolders)
const worker = json(join(pkg, 'roslyn/Worker.deps.json'))
for (const [id, lib] of Object.entries(worker.libraries)) {
  if (lib.type === 'project') continue
  const dir = folders.map(folder => join(folder, lib.path)).find(folder => existsSync(folder))
  if (!dir) throw Error('Missing NuGet package ' + id)
  const files = readdirSync(dir)
  const spec = readFileSync(join(dir, files.find(file => file.endsWith('.nuspec'))), 'utf8')
  const copyright = spec.match(/<copyright>([^<]+)<\/copyright>/)?.[1]
  if (!copyright || !spec.includes('<license type="expression">MIT</license>')) {
    throw Error('Review license for ' + id)
  }
  index.push(id + ' — MIT (see dotnet-LICENSE.txt) — ' + copyright)
  for (const file of files.filter(name => /notice|license/i.test(name))) {
    include(join(dir, file), id.replace('/', '-') + '-' + file)
  }
}

for (const name of Object.keys(json(join(pkg, 'typescript/package.json')).dependencies)) {
  const dir = join(pkg, 'typescript/node_modules', name)
  const { version } = json(join(dir, 'package.json'))
  for (const file of ['LICENSE.txt', 'ThirdPartyNoticeText.txt']) {
    const path = join('typescript/node_modules', name, file)
    if (!existsSync(join(pkg, path))) throw Error('Missing ' + path)
    index.push(name + ' ' + version + ' — ' + path)
  }
}
writeFileSync(join(out, 'INDEX.txt'), index.join('\n') + '\n')
