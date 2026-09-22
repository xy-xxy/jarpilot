@echo off
setlocal DisableDelayedExpansion
title JarPilot Agent 卸载

net session >nul 2>&1
if errorlevel 1 (
  echo [错误] 请右键"以管理员身份运行"本脚本
  pause
  exit /b 1
)

set "INSTALL_DIR=C:\jarpilot"
set "DATA_DIR=%INSTALL_DIR%\jarpilot-agent"
if not exist "%INSTALL_DIR%\jarpilot-agent.exe" (
  echo [提示] 未找到 %INSTALL_DIR%\jarpilot-agent.exe，可能未安装
  pause
  exit /b 0
)

echo 停止并卸载系统服务（本机受管的 jar 服务会一并停止）...
"%INSTALL_DIR%\jarpilot-agent.exe" --data-dir "%DATA_DIR%" stop
"%INSTALL_DIR%\jarpilot-agent.exe" --data-dir "%DATA_DIR%" uninstall
if errorlevel 1 goto :fail

echo.
echo [完成] 已卸载系统服务
echo 数据目录 %DATA_DIR%（服务定义/日志/备份/JDK）已保留。
echo 程序 %INSTALL_DIR%\jarpilot-agent.exe 也已保留；旧版数据不会被迁移或删除。
pause
exit /b 0

:fail
echo.
echo [错误] 卸载服务失败，程序和数据均未删除。
pause
exit /b 1
