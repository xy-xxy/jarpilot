JarPilot Agent 离线安装包（Windows）
=====================================

一、安装步骤
1. 把整个文件夹拷贝到目标机器（U盘/共享目录均可）
2. （可选）用记事本编辑 install.conf，预先填好控制端地址和令牌，
   格式：
     SERVER_URL=ws://192.168.1.9:7700
     TOKEN=你的令牌
   不填的话安装时会提示手动输入。
   令牌在控制端机器上执行 jarpilot-server token 查看。
3. （可选）若目标机器没装过 JDK：把绿色版 JDK 解压到本包的 jdk 文件夹
   （保证存在 jdk\bin\java.exe），安装时会自动复制并配置。
4. 右键 install.bat -> 以管理员身份运行，按提示完成。
   脚本用于首次安装；检测到已有服务或已有 agent.yaml 时会停止，
   不会自动切换旧服务的数据目录，也不会覆盖已有配置或 JDK。

装好后本机会出现在控制端 Web 面板里，之后添加服务、更新 jar、
改配置、看日志全部在面板上操作，不需要再登录这台机器。

二、目录说明
  程序位置: C:\jarpilot\jarpilot-agent.exe
  数据目录: C:\jarpilot\jarpilot-agent
  默认数据目录位于实际程序目录下；脚本的注册、接入、启动和状态查询
  均显式传入同一个 --data-dir，避免环境变量导致目录不一致。
    services\   每个 jar 服务的定义
    apps\       面板上传的 jar 默认存放处
    logs\       agent 与各服务日志（50MB 自动轮转）
    backups\    jar 历史版本（自动保留最近 5 份）
    jdk\        内置 JDK（若安装时提供）

三、常用命令（管理员 cmd）
  "C:\jarpilot\jarpilot-agent.exe" --data-dir "C:\jarpilot\jarpilot-agent" status
  "C:\jarpilot\jarpilot-agent.exe" --data-dir "C:\jarpilot\jarpilot-agent" svc list
  "C:\jarpilot\jarpilot-agent.exe" --data-dir "C:\jarpilot\jarpilot-agent" restart

四、卸载
  右键 uninstall.bat -> 以管理员身份运行（仅卸载服务，程序和数据全部保留）

五、系统要求
  Windows 7 及以上（32 位系统请使用 386 版安装包）

六、旧版安装
  已安装的服务和旧数据 C:\ProgramData\jarpilot 不会自动迁移。
  管理旧安装时应使用原程序并显式指定原数据目录，例如：
    "C:\jarpilot\jarpilot-agent.exe" --data-dir "C:\ProgramData\jarpilot" status
  更换程序或重新注册前请先确认原数据目录并备份，不要覆盖旧数据。
  对已保留的数据重新注册时，显式指定相同 --data-dir 执行 install、start，
  不需要重新 join 或覆盖配置。
