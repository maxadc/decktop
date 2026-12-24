@echo off
setlocal enabledelayedexpansion
REM decktop 一键编译脚本 (Windows cmd 版, 与 build.sh 对应)
REM
REM   build.cmd            构建 -> bin\decktop.exe (Windows) + bin\decktop (Linux 交叉)
REM   build.cmd win        只构建 Windows 版 -> bin\decktop.exe
REM   build.cmd test       单元测试
REM   build.cmd smoke      构建 Windows 版 + PTY 集成冒烟 (缩放/输入/鼠标/退出)
REM   build.cmd vet        go vet
REM   build.cmd clean      清理产物
REM
REM 默认离线构建 (依赖取自本地 module cache); 可用环境变量覆盖:
REM   GO=/path/to/go.exe  GOTOOLCHAIN=local|auto  GOPROXY=off|...  GOFLAGS=...  GOSUMDB=off
REM (Linux 专属的 install/smoke-linux 用 build.sh)

cd /d "%~dp0"

set "ACTION=%~1"
if "%ACTION%"=="" set "ACTION=build"

REM ---- 工具链探测 (对应 build.sh 的 GO 探测) ----
if "%GO%"=="" set "GO=go"
where "%GO%" >nul 2>&1
if errorlevel 1 (
  echo 找不到 Go 工具链 ^(可指定 GO=path\to\go.exe build.cmd^)
  exit /b 1
)

REM ---- 版本预检: 本机 go 低于 go.mod 要求时提示 (不阻断, go 自身会报错) ----
set "OLD_GOTOOLCHAIN=%GOTOOLCHAIN%"
set "GOTOOLCHAIN=local"
for /f %%v in ('%GO% env GOVERSION') do set "GOVER=%%v"
if defined OLD_GOTOOLCHAIN (set "GOTOOLCHAIN=%OLD_GOTOOLCHAIN%") else (set "GOTOOLCHAIN=")
if defined GOVER set "GOVER=%GOVER:go=%"
set "REQVER="
if exist go.mod for /f "tokens=2" %%v in ('findstr /b /r "^go " go.mod') do set "REQVER=%%v"
if defined REQVER for /f "tokens=1,2,3 delims=." %%a in ("%REQVER%.0") do (set "RMAJ=%%a" & set "RMIN=%%b")
if defined GOVER for /f "tokens=1,2,3 delims=." %%a in ("%GOVER%.0") do (set "GMAJ=%%a" & set "GMIN=%%b")
if not defined GMAJ set "GMAJ=0"
if not defined GMIN set "GMIN=0"
if not defined RMAJ set "RMAJ=99"
if not defined RMIN set "RMIN=99"
set "TOOLDING="
if !GMAJ! LSS !RMAJ! set "TOOLDING=1"
if !GMAJ! EQU !RMAJ! if !GMIN! LSS !RMIN! set "TOOLDING=1"
if defined TOOLDING echo [提示] 本机 go !GOVER! 低于 go.mod 要求 !REQVER!: 请安装更新的 Go; 或设 GOTOOLCHAIN=auto 并配可达的 GOPROXY 后重试

REM ---- bump_version: version.yml patch +1 写回, 拼 VERSION (对应 build.sh) ----
set "NEED_BUMP="
if /i "%ACTION%"=="build" set "NEED_BUMP=1"
if /i "%ACTION%"=="win" set "NEED_BUMP=1"
if /i "%ACTION%"=="smoke" set "NEED_BUMP=1"
if not defined NEED_BUMP goto skip_bump
if not exist version.yml (
  >version.yml (
    echo major: 0
    echo minor: 0
    echo patch: 0
  )
)
set "MAJ=0"
set "MIN=0"
set "PAT=0"
for /f "tokens=2" %%v in ('findstr /b "major:" version.yml') do set "MAJ=%%v"
for /f "tokens=2" %%v in ('findstr /b "minor:" version.yml') do set "MIN=%%v"
for /f "tokens=2" %%v in ('findstr /b "patch:" version.yml') do set "PAT=%%v"
set /a PAT+=1
set "VERSION=v%MAJ%.%MIN%.%PAT%"
REM 用 PowerShell 只替换 patch 行, 按 UTF-8 读写, 避免 cmd for/f 重写整文件把中文注释转码损坏
powershell -NoProfile -Command "$f='version.yml'; $t=[IO.File]::ReadAllText($f,[Text.Encoding]::UTF8); $t=[regex]::Replace($t,'(?m)^patch:.*$','patch: %PAT%'); [IO.File]::WriteAllText($f,$t,(New-Object Text.UTF8Encoding($false)))"
:skip_bump



REM ---- 构建信息: commit(短哈希, 有未提交改动加 -dirty) + UTC 日期 ----
set "COMMIT=dev"
REM git 可能被 GBK 编码的 .cmd shim 拦截: 临时切 936 代码页让 shim 正确解析, 用完恢复
for /f %%c in ('powershell -NoProfile -Command "[Console]::OutputEncoding.CodePage"') do set "OLDCP=%%c"
chcp 936 >nul
for /f %%h in ('git rev-parse --short HEAD 2^>nul') do set "COMMIT=%%h"
REM 注意: 外部命令一律用 call —— 本机 PATH 里 d:\dev\nodejs\git.cmd 会抢在
REM PortableGit 的 git.exe 之前, 批处理直接调 .cmd shim 不加 call 会转移控制权,
REM shim 结束 = 整个 cmd 会话退出 (表现为脚本在 git 行后静默终止)。
call git diff --quiet >nul 2>&1
if errorlevel 1 if not "%COMMIT%"=="dev" set "COMMIT=%COMMIT%-dirty"
if defined OLDCP chcp %OLDCP% >nul
for /f "usebackq" %%d in (`powershell -NoProfile -Command "[DateTime]::UtcNow.ToString('yyyy-MM-ddTHH:mm:ssZ')"`) do set "BUILD_DATE=%%d"
set "LDFLAGS=-s -w -X main.appVersion=%VERSION% -X main.buildCommit=%COMMIT% -X main.buildDate=%BUILD_DATE%"
set "BUILD_INFO=decktop %VERSION% commit %COMMIT% date %BUILD_DATE%"
if not exist bin mkdir bin

set "DO_WIN="
set "DO_LINUX="
if /i "%ACTION%"=="build" (set "DO_WIN=1" & set "DO_LINUX=1")
if /i "%ACTION%"=="win" set "DO_WIN=1"
if /i "%ACTION%"=="smoke" set "DO_WIN=1"

if defined DO_WIN (
  set "GOOS=windows"
  set "GOARCH=amd64"
  set "CGO_ENABLED=0"
  call "%GO%" build -trimpath -ldflags "%LDFLAGS%" -buildvcs=false -o bin\decktop.exe .\cmd\decktop
  if errorlevel 1 exit /b 1
  echo 构建完成: %CD%\bin\decktop.exe ^(windows/amd64^)
  echo %BUILD_INFO%
)

if defined DO_LINUX (
  set "GOOS=linux"
  set "GOARCH=amd64"
  set "CGO_ENABLED=0"
  call "%GO%" build -trimpath -ldflags "%LDFLAGS%" -buildvcs=false -o bin\decktop .\cmd\decktop
  if errorlevel 1 exit /b 1
  echo 构建完成: %CD%\bin\decktop ^(linux/amd64^)
  echo %BUILD_INFO%
)

if /i "%ACTION%"=="test" (
  call "%GO%" test ./...
  exit /b !ERRORLEVEL!
)
if /i "%ACTION%"=="vet" (
  call "%GO%" vet ./...
  exit /b !ERRORLEVEL!
)
if /i "%ACTION%"=="clean" (
  if exist bin rmdir /s /q bin
  echo 已清理: bin\
  exit /b 0
)
if /i "%ACTION%"=="smoke" (
  where python >nul 2>&1
  if errorlevel 1 (
    echo 找不到 python ^(smoke 需要 python scripts\smoke_test.py^)
    exit /b 1
  )
  call python scripts\smoke_test.py bin\decktop.exe
  exit /b !ERRORLEVEL!
)
if /i "%ACTION%"=="build" exit /b 0
if /i "%ACTION%"=="win" exit /b 0

echo 未知动作: %ACTION%
echo 可用: build / win / test / smoke / vet / clean
exit /b 1