@echo off
rem 本文件编码 = GBK/CP936，行尾 CRLF。别改成 UTF-8、别加 chcp：
rem cmd 在 65001 下按字节回读批处理会漂移，中文行会从中间断开被当命令执行。
setlocal EnableExtensions
cd /d "%~dp0"

echo ==============================================
echo   构建 Mowen AI 工作台 —— Windows 桌面版
echo ==============================================
echo.

where go >nul 2>&1
if errorlevel 1 (
  echo [失败] 没找到 go：先装 Go 工具链，或把 go.exe 所在目录加进 PATH。
  echo        本仓 go.mod 声明 go 1.26.0，需要 1.26 或更新。
  pause
  exit /b 1
)

rem 知识库的本地嵌入走 cgo（ONNX Runtime 的 Go 绑定）：
rem 没 C 编译器就别往下走了 —— 那份 exe 建得出来，可知识库、OCR、图像理解全退成桩，
rem 而这种坏法构建成功、启动日志一切正常，只在用户点「扫描目录并入库」时才炸。
rem 更别退回 CGO_ENABLED=0 的纯 Go 构建：那不是省事，是把交付面的能力整族摘掉。
where gcc >nul 2>&1
if errorlevel 1 (
  echo [失败] 没找到 gcc：知识库的嵌入要用 cgo，需要一套 C 编译器。
  echo        装 MinGW-w64，把它下面的 bin 目录加进 PATH，然后重跑本脚本。
  echo        本机现有的那份在 F:\Program\mingw64\bin，可以直接拿来用。
  pause
  exit /b 1
)

for /f "delims=" %%v in ('go version') do echo [1/3] %%v

set "OUT=%~dp0server.exe"
set "TAGS=desktop,production"

echo [2/3] 构建带桌面外壳的 exe（tags=%TAGS%，CGO_ENABLED=1，知识库嵌在里面）...
if not exist "%~dp0.mowen\onnxruntime\lib\onnxruntime.dll" (
  echo        [提醒] 这份 exe 照样能构建出来，但本机找不到 .mowen\onnxruntime\lib\onnxruntime.dll，知识库用不了。
  echo               真要跑知识库就换打包那一份，或把这枚 onnxruntime.dll 放进上面那个目录里。
)
set "GOOS=windows"
set "GOARCH=amd64"
rem CGO_ENABLED=1 是知识库嵌入的硬要求。纯 Go（=0）那份没有它，别当省事。
rem 这里只建「本机跑的那份」；交付面那份在 pack_desktop.bat 里，两边现在都是 CGO=1。
rem 两边的分工写在 docs/knowledge-base-embeddinggemma-qdrant.md 的 R1。
set "CGO_ENABLED=1"
go build -trimpath -ldflags "-H=windowsgui" -tags "%TAGS%" -o "%OUT%" ./src/cmd/server
if errorlevel 1 (
  echo.
  echo [失败] 构建没成功。最常见的两条：
  echo        1^) server.exe 正在运行，链接器写不进去 —— 先在窗口里退出应用再重跑本脚本；
  echo        2^) 上面 go build 打出来的那句才是真正的原因。
  pause
  exit /b 1
)

if not exist "%OUT%" (
  echo [失败] go build 报成功，却没产出 %OUT%
  pause
  exit /b 1
)
for %%F in ("%OUT%") do echo        产出 %%~fF（%%~zF 字节，%%~tF）

rem agent-desktop FFI DLL（内嵌固定版本）：拷到 exe 旁边，供本机运行时加载。
rem 缺这枚 DLL 只会让 agent_desktop 那一族工具不可用，服务本身照常起。
if exist "%~dp0.mowen\agent-desktop\agent_desktop_ffi.dll" (
  copy /y "%~dp0.mowen\agent-desktop\agent_desktop_ffi.dll" "%~dp0" >nul
)
echo [3/3] 把桌面快捷方式指向这个 exe...
powershell -NoProfile -ExecutionPolicy Bypass -Command ^
 "$ErrorActionPreference='Stop';" ^
 "$exe='%OUT%';" ^
 "$lnk=Join-Path ([Environment]::GetFolderPath('Desktop')) 'Mowen AI 工作台.lnk';" ^
 "$s=(New-Object -ComObject WScript.Shell).CreateShortcut($lnk);" ^
 "$s.TargetPath=$exe;" ^
 "$s.WorkingDirectory=(Split-Path $exe -Parent);" ^
 "$s.Arguments='';" ^
 "$s.IconLocation=$exe+',0';" ^
 "$s.Description='Mowen AI 工作台：双击进托盘，右键图标选「打开主界面」';" ^
 "$s.Save();" ^
 "Write-Host ('       已写 '+$lnk)"
if errorlevel 1 echo [警告] 快捷方式没写成，不影响 exe 本身：直接双击 %OUT% 一样能起。

echo.
echo 完成。桌面上双击「Mowen AI 工作台」即可启动。
echo   不带参数 = 起后台服务 + 右下角一枚托盘图标，不开窗口（数据根取 exe 同目录下的 .mowen）
echo   要主界面：在托盘图标上右键选「打开主界面」，或照下面那样直接起窗口
echo   直接开原生窗口： "%OUT%" --window
echo   连托盘也不要（纯后台）： "%OUT%" --no-tray
echo   登记开机自启： "%OUT%" --autostart=enable
echo   取消开机自启： "%OUT%" --autostart=disable
echo   查看自启状态： "%OUT%" --autostart=status
echo.
pause
