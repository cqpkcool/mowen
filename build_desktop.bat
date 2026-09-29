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

for /f "delims=" %%v in ('go version') do echo [1/3] %%v

set "OUT=%~dp0server.exe"
set "TAGS=desktop,production"

echo [2/3] 构建带桌面外壳的 exe（tags=%TAGS%）...
set "GOOS=windows"
set "GOARCH=amd64"
set "CGO_ENABLED=0"
go build -trimpath -tags "%TAGS%" -o "%OUT%" ./src/cmd/server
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
