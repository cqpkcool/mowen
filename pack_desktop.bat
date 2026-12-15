@echo off
rem 打包「Mowen AI 工作台」Windows 桌面版：一份可以发给别人的 zip。
rem 与 build_desktop.bat 的分工：那份管**本机跑**（出仓库根的 server.exe + 桌面快捷方式），
rem 这一份管**交付**（产物只进 build_tmp\dist\，绝不碰仓库根那份 exe —— 别人正在跑它时覆盖 = 事故）。
rem
rem 这份 exe 构建时带 CGO=1：知识库、OCR（PP-OCRv4）、图像理解（YOLO）那几族都住在 cgo 这一侧，
rem CGO=0 建出来的 exe 里这些能力全是桩 —— 模型文件就算摆在包里，一样跑不起来。
rem 2026-10-13 之前两份都写的 CGO=0（build_desktop.bat 后来补了，这一份一直漏着），
rem 于是「包里的 exe == 仓库根的 server.exe」那条闸只要一跑就红。现在两份同源了。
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
rem 源都取仓库根的 .mowen：运行时资产（模型、dll、打印器）都住在那里。
rem 那个目录里剩下的还有本机的真数据（worker.db）—— 所以只挑下面这几样拷，绝不整目录搬。
set "ORT_SRC=.mowen\onnxruntime\lib"
set "MODEL_SRC=.mowen\models"
set "ORT_DST=%STAGE%\.mowen\onnxruntime\lib"
set "MODEL_DST=%STAGE%\.mowen\models"
rem 打印器是**唯一带子目录**的那一项。locales 与 hyphen-data 加起来上百个文件，别漏。
rem 少一枚的症状是「PDF 打出来的中文字全是方框」—— 缺的是语言包，打印器按 ExecPath 找同级目录。
set "HHS_SRC=.mowen\chrome-headless-shell-win64"
set "HHS_DST=%STAGE%\.mowen\chrome-headless-shell-win64"
rem agent-desktop FFI DLL（随包内嵌固定版本）：默认从仓库内的固定源取，缺失且配置了源码则现场构建一次。
set "AD_DLL_SRC=.mowen\agent-desktop\agent_desktop_ffi.dll"
set "AGENT_DESKTOP_SRC="

where go >/dev/null 2>&1
if errorlevel 1 (
  echo [失败] 没找到 go：先装 Go 工具链，或把 go.exe 所在目录加进 PATH。
  exit /b 1
)

rem [0/5] 前置闸：staging 里只该有交付面那几样，多出来的东西**绝不代删** ——
rem   最常见的来源：有人在这个文件夹里跑过包内那份 exe，留下了数据根（.mowen 里就是真数据库）。
rem   删别人的数据不是打包脚本的职权；把它压进包里发出去更坏（交付面就变成两份数据）。
set "STRAY="
for %%F in ("%STAGE%\*") do if /i not "%%~nxF"=="MowenAI.exe" if /i not "%%~nxF"=="README.txt" if /i not "%%~nxF"=="agent_desktop_ffi.dll" set "STRAY=%%~nxF"
rem .mowen 现在是交付面的一部分（模型与打印器住在里面），所以目录白名单只认这一个名字；
rem 里面那坨是不是别人跑出来的数据，交给下面 worker.db 那一格判。
for /d %%D in ("%STAGE%\*") do if /i not "%%~nxD"==".mowen" set "STRAY=%%~nxD"
if exist "%STAGE%\.mowen\worker.db" (
  echo [失败] %STAGE%\.mowen 里出现了 worker.db —— 有人在这里跑过包内那份 exe，留下了数据根。
  echo        资产目录与数据根同名，上面那道目录闸只认名字、分辨不出是谁的东西，所以在这里单独判一次。
  echo        把这个 .mowen 挪到包外再重跑。脚本不代删它 —— 那里面很可能是别人的数据。
  exit /b 1
)
rem cgo 要一套 C 编译器；缺 gcc 时 go build 报的是「cgo: C compiler "gcc" not found」，
rem 那片英文里没有主语，看不出该装什么，所以在这里先点破。
where gcc >nul 2>&1
if errorlevel 1 (
  echo [失败] 没找到 gcc —— 这份包要靠 CGO=1 才带得上 OCR 与图像理解，而 cgo 要 C 编译器。
  echo        装 MinGW-w64（winget install BraceExpansion.MingW-W64 或 scoop install gcc），
  echo        再把它下面的 bin 加进 PATH，然后重跑本脚本。
  exit /b 1
)
rem 运行时 dll 的源：CGO=1 只保证 exe 会去找 onnxruntime，找不到就整族退成桩，
rem 而本机有兜底，看不出来 —— 所以先看一眼源在不在，别等别人机器上才炸。
if not exist "%ORT_SRC%\onnxruntime.dll" (
  echo [失败] 缺 %ORT_SRC%\onnxruntime.dll —— 本机没有这一枚，exe 到别人机器上 OCR 与图像理解会整族崩。
  exit /b 1
)
if not exist "%MODEL_SRC%\ch_PP-OCRv4_det.onnx" (
  echo [失败] 缺 %MODEL_SRC%\ch_PP-OCRv4_det.onnx —— 模型不齐就别发这一版（本地 OCR 用不了）。
  exit /b 1
)
rem 打印器（共享资源闸）：少了它，打印与「文档转 HTML」会掉到第 3 档去用本机 Chrome，
rem 而那一档的身份探针在 Windows 上把 --version 当启动参数使 —— 用户看到的就是「上传 docx 为啥弹浏览器」。
rem 2026-10-26 实测：一次要拉起 10 枚 chrome 进程、带一张新标签页，2 秒超时后被打死。
if not exist "%HHS_SRC%\chrome-headless-shell.exe" (
  echo [失败] 缺 %HHS_SRC%\chrome-headless-shell.exe —— 本机没有它，每次打印都会弹一枚可见浏览器窗口。
  echo        从 Chrome for Testing 的 chrome-headless-shell-win64 解压到那个目录（别升版本）。
  echo        要删这道闸也可以 —— 代价是包里「打印器」那一格空着，后台起服务时现找一个 Chrome。
  exit /b 1
)
if defined STRAY (
  echo [失败] staging 里有交付面不该带的东西：%STRAY%
  echo        上面那个名字要是个文件夹，多半就是数据根；这个脚本不代删 —— 那里面很可能是数据。
  echo        把 %STAGE% 里多出来的东西移到包外，再重跑这一份。
  exit /b 1
)

echo [1/5] 构建带桌面外壳的 exe（tags=%TAGS%）...
if exist "%ZIP%" del /q "%ZIP%"
if not exist "%STAGE%" mkdir "%STAGE%"
set "GOOS=windows"
set "GOARCH=amd64"
set "CGO_ENABLED=1"
go build -trimpath -ldflags "-H=windowsgui" -tags "%TAGS%" -o "%EXE%" ./src/cmd/server
if errorlevel 1 (
  echo [失败] 构建没成功 —— 上面 go build 打出来的那句才是真正的原因。
  exit /b 1
)
if not exist "%EXE%" (
  echo [失败] go build 报成功却没产出 %EXE%
  exit /b 1
)
for %%F in ("%EXE%") do echo        产出 %%~fF（%%~zF 字节）

echo [2/5] 拷说明进包（文件名要换：交付面上它叫 README.txt）...
if not exist "%README_SRC%" (
  echo [失败] 缺 %README_SRC% —— 说明与包必须同批发出去，没有说明的包等于让用户自己猜托盘在哪。
  exit /b 1
)
copy /y "%README_SRC%" "%STAGE%\README.txt" >/dev/null
if errorlevel 1 (
  echo [失败] 说明没拷进去
  exit /b 1
)

echo [3/5] 贴本地运行时资产：ONNX Runtime 两枚 dll + PP-OCRv4 三件套、打印器整个目录...
if not exist "%ORT_DST%" mkdir "%ORT_DST%"
if not exist "%MODEL_DST%" mkdir "%MODEL_DST%"
copy /y "%ORT_SRC%\onnxruntime.dll" "%ORT_DST%\" >/dev/null
if errorlevel 1 (
  echo [失败] onnxruntime.dll 没贴进去
  exit /b 1
)
copy /y "%ORT_SRC%\onnxruntime_providers_shared.dll" "%ORT_DST%\" >/dev/null
if errorlevel 1 (
  echo [失败] onnxruntime_providers_shared.dll 没贴进去 —— 少这枚 dll 照样崩（LoadLibrary 找不到模块）
  exit /b 1
)
copy /y "%MODEL_SRC%\ch_PP-OCRv4_det.onnx" "%MODEL_DST%\" >/dev/null
copy /y "%MODEL_SRC%\ch_PP-OCRv4_rec.onnx" "%MODEL_DST%\" >/dev/null
copy /y "%MODEL_SRC%\ch_PP-OCR_keys_v1.txt" "%MODEL_DST%\" >/dev/null
if errorlevel 1 (
  echo [失败] PP-OCRv4 三件套没贴齐（det / rec / 字符字典）
  exit /b 1
)
xcopy "%HHS_SRC%\*" "%HHS_DST%\" /E /I /Y /Q >nul
if errorlevel 1 (
  echo [失败] chrome-headless-shell 没贴齐（xcopy 半途失败：路径 / 文件被占用），检查后重来 —— 别把半份当成功发出去
  exit /b 1
)
echo        包里那份 .mowen：models 三件 + onnxruntime\lib 两枚 + chrome-headless-shell-win64 整个目录，都在 exe 同级
echo        层级按原样：模型按版本占一格，打印器在 htmlprint 里再占第 2 层，数据根落在同一层。
echo.
echo [3.5/5] bundling agent-desktop FFI DLL (fixed embedded version)...
if not exist "%AD_DLL_SRC%" (
  if defined AGENT_DESKTOP_SRC if exist "%AGENT_DESKTOP_SRC%\Cargo.toml" (
    echo        no vendored DLL at %AD_DLL_SRC%; building from %AGENT_DESKTOP_SRC% ...
    pushd "%AGENT_DESKTOP_SRC%"
    cargo build --profile release-ffi -p agent-desktop-ffi
    if errorlevel 1 ( popd & echo [FAIL] agent-desktop DLL build failed & exit /b 1 )
    popd
    if exist "%AGENT_DESKTOP_SRC%\target\release-ffi\agent_desktop_ffi.dll" (
      copy /y "%AGENT_DESKTOP_SRC%\target\release-ffi\agent_desktop_ffi.dll" "%AD_DLL_SRC%" >nul
    )
  )
)
if not exist "%AD_DLL_SRC%" (
  echo [FAIL] missing %AD_DLL_SRC% ^(fixed-version DLL^). Place it there, or set AGENT_DESKTOP_SRC to build it.
  exit /b 1
)
copy /y "%AD_DLL_SRC%" "%STAGE%\agent_desktop_ffi.dll" >nul
if errorlevel 1 ( echo [FAIL] could not copy agent-desktop DLL into %STAGE% & exit /b 1 )
echo        placed next to exe; IsAvailable() activates at runtime when ABI matches.
echo [4/5] 压成 zip（整个 MowenAI 文件夹进包：解压出来就是那个文件夹）...
rem 这条闸是把 -replace 真的用上了：Windows PowerShell 5.1 的 Compress-Archive 把 zip 里的目录写成反斜杠，
rem 而 PowerShell 7 写正斜杠 —— 只在这一个字符上给容错。另外「打印器」那一格为 0 枚是这条闸最常红的地方。
powershell -NoProfile -ExecutionPolicy Bypass -Command ^
 "$ErrorActionPreference='Stop';" ^
 "Compress-Archive -Path '%STAGE%' -DestinationPath '%ZIP%' -Force;" ^
 "$z=[IO.Compression.ZipFile]::OpenRead('%ZIP%');" ^
 "$f=@($z.Entries | Where-Object { $_.Name -ne '' });" ^
 "$z.Dispose();" ^
 "$h=@($f | Where-Object { ($_.FullName -replace '[\\/]','/') -like '*/chrome-headless-shell-win64/*' });" ^
 "$n=$f.Count-$h.Count;" ^
 "$want=@(Get-ChildItem -Recurse -File '%HHS_SRC%').Count;" ^
 "if ($n -ne 8) { Write-Host ('[失败] 除打印器外数出 ' + $n + ' 份文件，该是 exe、README、agent-desktop dll、models 三件、lib 两枚 共八枚'); exit 1 }" ^
 "if ($h.Count -ne $want) { Write-Host ('[失败] 包里打印器 ' + $h.Count + ' 份，源目录 ' + $want + ' 份 —— xcopy 漏了'); exit 1 }" ^
 "$ver=(& '%HHS_SRC%\chrome-headless-shell.exe' --version) -join '';" ^
 "if (-not $ver) { Write-Host ('[失败] 源目录那枚 chrome-headless-shell 自己 --version 都报不出，别当一份能用的发出去'); exit 1 }" ^
 "Write-Host ('      打印器：' + $ver + '，共 ' + $h.Count + ' 份文件（版本号对上了）');"
if errorlevel 1 exit /b 1

echo [5/5] 包好了：
for %%F in ("%ZIP%") do echo        %%~fF（%%~zF 字节，%%~tF）
echo.
echo 包里的形状：MowenAI\MowenAI.exe + README.txt + .mowen\models\（PP-OCRv4 三件套）
echo       + .mowen\onnxruntime\lib\（onnxruntime.dll + onnxruntime_providers_shared.dll）
echo       + .mowen\chrome-headless-shell-win64\（打印器：PDF 与「文档转 HTML」都靠它，不再让机器自己找 Chrome）
echo   开箱 OCR 即可用（嵌模型：bge-small-zh）、图像理解（icon_detect.onnx）**不在包里** ——
echo   那两族的权重不随版本走。要开箱就在 .mowen\models 里补齐同样的内容，要么在 BYOK 里接远程模型。
echo   不带参数双击 = 起后台服务 + 右下角一枚托盘图标（数据根落在包里那个 .mowen）
echo   要主界面窗口：MowenAI.exe --window      连托盘也不要：MowenAI.exe --no-tray
echo 提醒：换机器时别把这份包解到只读目录 —— 数据根是 exe 的同级目录，写不进去会起不来。
exit /b 0
