#!/usr/bin/env python3
"""Build checksummed, runtime-free release archives and a Homebrew formula."""
import concurrent.futures,hashlib,os,pathlib,re,subprocess,sys,tarfile,zipfile
ROOT=pathlib.Path(__file__).resolve().parent.parent
version=sys.argv[1].removeprefix('v') if len(sys.argv)>1 else ''
if not re.fullmatch(r'\d+\.\d+\.\d+(?:-[A-Za-z0-9.-]+)?',version):raise SystemExit('usage: scripts/release.py VERSION')
dist=ROOT/'dist'/version;dist.mkdir(parents=True,exist_ok=True)
def build(target):
 osname,arch=target
 name=f'agent-library-cli_{version}_{osname}_{arch}'
 folder=dist/name;folder.mkdir(exist_ok=True)
 binary=folder/('al.exe' if osname=='windows' else 'al')
 env={**os.environ,'CGO_ENABLED':'0','GOOS':osname,'GOARCH':arch}
 subprocess.run(['go','build','-trimpath','-ldflags',f'-s -w -X github.com/croutoncreations/agent-library-cli/internal/cli.Version={version}','-o',str(binary),'./cmd/al'],cwd=ROOT,env=env,check=True)
 if osname=='windows':
  archive=dist/(name+'.zip')
  with zipfile.ZipFile(archive,'w',compression=zipfile.ZIP_DEFLATED) as z:
   z.write(binary,binary.name);z.write(ROOT/'LICENSE','LICENSE');z.write(ROOT/'THIRD_PARTY_NOTICES.md','THIRD_PARTY_NOTICES.md')
 else:
  archive=dist/(name+'.tar.gz')
  with tarfile.open(archive,'w:gz') as t:
   t.add(binary,arcname='al');t.add(ROOT/'LICENSE',arcname='LICENSE');t.add(ROOT/'THIRD_PARTY_NOTICES.md',arcname='THIRD_PARTY_NOTICES.md')
 return archive.name,hashlib.sha256(archive.read_bytes()).hexdigest()
with concurrent.futures.ThreadPoolExecutor(max_workers=3) as pool: hashes=dict(pool.map(build,[(o,a) for o in ['darwin','linux','windows'] for a in ['amd64','arm64']]))
(dist/'checksums.txt').write_text(''.join(f'{h}  {n}\n' for n,h in sorted(hashes.items())))
(dist/'VERSION').write_text(version+'\n')
(dist/'install.sh').write_bytes((ROOT/'scripts/install.sh').read_bytes())
formula='''class AgentLibraryCli < Formula
  desc "Simple remote file management for Agent Library"
  homepage "https://github.com/croutoncreations/agent-library-cli"
  version "VERSION"
  license "MIT"
'''.replace('VERSION',version)
for osname,brewos in [('darwin','macos'),('linux','linux')]:
 formula+=f'  on_{brewos} do\n'
 for arch,brewarch in [('arm64','arm'),('amd64','intel')]:
  name=f'agent-library-cli_{version}_{osname}_{arch}.tar.gz'
  formula+=f'    on_{brewarch} do\n      url "https://github.com/croutoncreations/agent-library-cli/releases/download/v{version}/{name}"\n      sha256 "{hashes[name]}"\n    end\n'
 formula+='  end\n'
formula+='''
  def install
    bin.install "al"
    generate_completions_from_executable(bin/"al", "completion")
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/al --version")
    assert_match "remote file management", shell_output("#{bin}/al --help")
  end
end
'''
(dist/'agent-library-cli.rb').write_text(formula)
print(dist)
