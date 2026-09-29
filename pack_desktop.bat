@echo off
rem 打包「Mowen AI 工作台」Windows 桌面版：一份可以发给别人的 zip。
rem 与 build_desktop.bat 的分工：那份管**本机跑**（出仓库根的 server.exe + 桌面快捷方式），
rem 这一份管**交付**（产物只进 build_tmp\dist\，绝不碰仓库根那份 exe —— 别人正在跑它时覆盖 = 事故）。
rem
rem 这份文件不写 pause：它是要在终端里看结果的，失败必须把最后那几行留在屏幕上。
rem
rem 编码 = GBK/CP936，行尾 CRLF，别改成 UTF-8、别加 chcp（同 build_desktop.bat 头部那条：
rem cmd 在 65001 下按字节回读批处理会漂移，中文行会从中间断开被当命令执行）。
setlocal EnableExtensions
cd /d "%~dp0"

set "TAGS=desktop,production"
set "DIST=%~dp0build_tmp\dist"
set "STAGE=%DIST%\MowenAI"
set "EXE=%STAGE%\MowenAI.exe"
set "README_SRC=docs\desktop-readme.txt"
set "ZIP=%DIST%\MowenAI-win-x64.zip"

where go >/dev/null 2>&1
if errorlevel 1 (
  echo [失败] 没找到 go：先装 Go 工具链，或把 go.exe 所在目录加进 PATH。
  exit /b 1
)

rem [0/4] 前置闸：staging 里只该有交付面那两枚。多出来的东西**绝不代删** ——
rem   最常见的来源是有人在这个文件夹里跑过包内那份 exe，留下了数据根（.mowen 里就是真数据库）。
rem   删别人的数据不是打包脚本的职权；而把它压进包里发出去更坏（交付面就变成两份数据）。
set "STRAY="
for %%F in ("%STAGE%\*") do if /i not "%%~nxF"=="MowenAI.exe" if /i not "%%~nxF"=="README.txt" set "STRAY=%%~nxF"
for /d %%D in ("%STAGE%\*") do set "STRAY=%%~nxD"
if defined STRAY (
  echo [失败] staging 里有交付面不该带的东西：%STRAY%
  echo        上面那个名字要是个文件夹，多半就是数据根；这个脚本不代删它 —— 那里面很可能是数据。
  echo        把 %STAGE% 里多出来的东西移到包外，再重跑这一份。
  exit /b 1
)

echo [1/4] 构建带桌面外壳的 exe（tags=%TAGS%）...
if exist "%ZIP%" del /q "%ZIP%"
if not exist "%STAGE%" mkdir "%STAGE%"
set "GOOS=windows"
set "GOARCH=amd64"
set "CGO_ENABLED=0"
go build -trimpath -tags "%TAGS%" -o "%EXE%" ./src/cmd/server
if errorlevel 1 (
  echo [失败] 构建没成功 —— 上面 go build 打出来的那句才是真正的原因。
  exit /b 1
)
if not exist "%EXE%" (
  echo [失败] go build 报成功却没产出 %EXE%
  exit /b 1
)
for %%F in ("%EXE%") do echo        产出 %%~fF（%%~zF 字节）

echo [2/4] 拷说明进包（文件名要换：交付面上它叫 README.txt）...
if not exist "%README_SRC%" (
  echo [失败] 缺 %README_SRC% —— 说明与包必须同批发出去，没有说明的包等于让用户自己猜托盘在哪。
  exit /b 1
)
copy /y "%README_SRC%" "%STAGE%\README.txt" >/dev/null
if errorlevel 1 (
  echo [失败] 说明没拷进去
  exit /b 1
)

echo [3/4] 压成 zip（整个 MowenAI 文件夹进包，解压即得那个文件夹）...
powershell -NoProfile -ExecutionPolicy Bypass -Command ^
 "$ErrorActionPreference='Stop';" ^
 "Compress-Archive -Path '%STAGE%' -DestinationPath '%ZIP%' -Force;" ^
 "$z=[IO.Compression.ZipFile]::OpenRead('%ZIP%');" ^
 "$n=($z.Entries | Where-Object { $_.Name -ne '' }).Count;" ^
 "$z.Dispose();" ^
 "if ($n -ne 2) { Write-Host ('[失败] 包里有 ' + $n + ' 份文件，该是 MowenAI.exe 与 README.txt 两枚'); exit 1 }"
if errorlevel 1 exit /b 1

echo [4/4] 包好了：
for %%F in ("%ZIP%") do echo        %%~fF（%%~zF 字节，%%~tF）
echo.
echo 包里的形状：MowenAI\MowenAI.exe + MowenAI\README.txt
echo   不带参数双击 = 起后台服务 + 右下角一枚托盘图标（数据根落在这个文件夹里的 .mowen）
echo   要主界面窗口：MowenAI.exe --window      连托盘也不要：MowenAI.exe --no-tray
echo 提醒：换机器时别把这份包解到只读目录 —— 数据根是 exe 的同级目录，写不进去会起不来。
exit /b 0
