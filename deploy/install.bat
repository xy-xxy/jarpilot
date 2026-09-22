@echo off
setlocal DisableDelayedExpansion
title JarPilot Agent 离线安装

net session >nul 2>&1
if errorlevel 1 (
  echo [错误] 请右键"以管理员身份运行"本脚本
  pause
  exit /b 1
)

set "PKG_DIR=%~dp0"
set "INSTALL_DIR=C:\jarpilot"
set "DATA_DIR=%INSTALL_DIR%\jarpilot-agent"

sc query jarpilot-agent >nul 2>&1
if not errorlevel 1 (
  echo [错误] 检测到已注册的 jarpilot-agent 服务，本脚本不会更改其数据目录。
  echo 请先使用原程序和原 --data-dir 管理或卸载旧服务；旧数据不会自动迁移。
  goto :fail
)
if exist "%DATA_DIR%\agent.yaml" (
  echo [错误] 检测到已有配置 %DATA_DIR%\agent.yaml，不会覆盖。
  echo 如需重新注册，请显式使用原 --data-dir 执行 install/start。
  goto :fail
)
if exist "%DATA_DIR%" if not exist "%DATA_DIR%\." (
  echo [错误] 数据目录位置已被文件占用: %DATA_DIR%
  goto :fail
)
if exist "%PKG_DIR%jdk\bin\java.exe" if exist "%DATA_DIR%\jdk" (
  echo [错误] 已有 JDK 目录 %DATA_DIR%\jdk，不会合并或覆盖。
  goto :fail
)

echo ============================================
echo   JarPilot Agent 离线安装
echo   安装目录: %INSTALL_DIR%
echo   数据目录: %DATA_DIR%
echo ============================================
echo.

set "SERVER_URL="
set "TOKEN="
if exist "%PKG_DIR%install.conf" (
  for /f "usebackq tokens=1,* delims==" %%a in ("%PKG_DIR%install.conf") do (
    if /i "%%a"=="SERVER_URL" set "SERVER_URL=%%b"
    if /i "%%a"=="TOKEN" set "TOKEN=%%b"
  )
)
if "%SERVER_URL%"=="" set /p "SERVER_URL=控制端地址(如 ws://192.168.1.9:7700): "
if "%TOKEN%"=="" set /p "TOKEN=接入令牌(在控制端执行 jarpilot-server token 查看): "
if "%SERVER_URL%"=="" (
  echo [错误] 控制端地址不能为空
  pause
  exit /b 1
)
if "%TOKEN%"=="" (
  echo [错误] 接入令牌不能为空
  goto :fail
)

if not exist "%INSTALL_DIR%" mkdir "%INSTALL_DIR%"
copy /y "%PKG_DIR%jarpilot-agent.exe" "%INSTALL_DIR%\jarpilot-agent.exe" >nul
if errorlevel 1 (
  echo [错误] 复制程序失败（若为升级安装，请先执行 uninstall.bat 或停止服务）
  pause
  exit /b 1
)

set "WITH_JDK=0"
if exist "%PKG_DIR%jdk\bin\java.exe" (
  echo 检测到内置 JDK，复制到 %DATA_DIR%\jdk ...
  xcopy /e /i /y /q "%PKG_DIR%jdk" "%DATA_DIR%\jdk" >nul
  if errorlevel 1 goto :fail
  set "WITH_JDK=1"
)

echo 注册系统服务...
"%INSTALL_DIR%\jarpilot-agent.exe" --data-dir "%DATA_DIR%" install
if errorlevel 1 goto :fail

rem agent 自身崩溃时由 Windows 服务管理器自动重启（5s/10s/30s 递增，每天重置计数）
sc failure jarpilot-agent reset= 86400 actions= restart/5000/restart/10000/restart/30000 >nul 2>&1

echo 写入控制端配置...
if "%WITH_JDK%"=="1" (
  "%INSTALL_DIR%\jarpilot-agent.exe" --data-dir "%DATA_DIR%" join "%SERVER_URL%" --token "%TOKEN%" --java-home "%DATA_DIR%\jdk"
) else (
  "%INSTALL_DIR%\jarpilot-agent.exe" --data-dir "%DATA_DIR%" join "%SERVER_URL%" --token "%TOKEN%"
)
if errorlevel 1 goto :fail

echo 启动服务...
"%INSTALL_DIR%\jarpilot-agent.exe" --data-dir "%DATA_DIR%" start
if errorlevel 1 goto :fail

echo.
"%INSTALL_DIR%\jarpilot-agent.exe" --data-dir "%DATA_DIR%" status
if errorlevel 1 goto :fail
echo.
echo [完成] JarPilot Agent 已安装并启动，稍后可在控制端 Web 面板看到本机上线
pause
exit /b 0

:fail
echo.
echo [错误] 安装失败，请截图以上输出排查
pause
exit /b 1
