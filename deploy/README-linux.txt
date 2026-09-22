JarPilot Agent 离线安装包（Linux）
===================================

一、安装步骤
1. 把整个目录拷贝到目标机器
2. （可选）编辑 install.conf 预填控制端地址和令牌：
     SERVER_URL=ws://192.168.1.9:7700
     TOKEN=你的令牌
   令牌在控制端机器上执行 jarpilot-server token 查看。
3. （可选）若目标机器没装过 JDK：把绿色版 JDK 解压到本包的 jdk 目录
   （保证存在 jdk/bin/java），安装时自动复制并配置。
4. 执行:  sudo ./install.sh
   脚本用于首次安装；检测到已有服务、旧程序入口或已有 agent.yaml 时会停止，
   不会自动切换旧服务的数据目录，也不会覆盖已有配置或 JDK。

二、目录说明
  实际程序: /opt/jarpilot/jarpilot-agent.bin
  命令入口: /usr/local/bin/jarpilot-agent（指向实际程序的符号链接）
  数据目录: /opt/jarpilot/jarpilot-agent
  安装包中的源程序仍名为 jarpilot-agent；安装时增加 .bin 后缀，
  避免无扩展名程序与同级同名数据目录冲突。
  未指定 --data-dir 时，默认目录按真实程序位置计算，不按符号链接位置计算。
    services/  服务定义    apps/     上传的 jar
    logs/      日志        backups/  jar 历史版本    jdk/  内置 JDK

三、常用命令
  jarpilot-agent --data-dir /opt/jarpilot/jarpilot-agent status
  jarpilot-agent --data-dir /opt/jarpilot/jarpilot-agent svc list
  jarpilot-agent --data-dir /opt/jarpilot/jarpilot-agent restart

四、卸载
  sudo ./uninstall.sh   （只停止并卸载系统服务，程序、命令入口和数据全部保留）

五、旧版安装
  已安装的服务和旧数据 /opt/jarpilot 不会自动迁移。
  管理旧安装时应使用原程序并显式指定原数据目录，例如：
    /usr/local/bin/jarpilot-agent --data-dir /opt/jarpilot status
  更换程序或重新注册前请先确认原数据目录并备份；不要直接覆盖旧入口或数据。
  对已保留的数据重新注册时，使用实际程序并显式指定相同 --data-dir，
  执行 install、start，不需要重新 join 或覆盖配置。
