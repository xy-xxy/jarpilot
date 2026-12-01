package agent

// JDK, Nacos and binary-service installation actions.

import (
	"encoding/json"
	"log"

	"jarpilot/internal/proto"
)

func handleJdkList(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	list, err := c.JdkList()
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"jdks": list})
}

func handleJdkRegister(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.JdkRegisterPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.JdkRegister(p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleJdkUnregister(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.JdkNamePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.JdkUnregister(p.Name)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleJdkInstall(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.JdkInstallPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	log.Printf("收到 JDK 安装指令: %s (%d bytes)", p.Name, p.Size)
	out, err := c.JdkInstall(p, downloaders...)
	if err != nil {
		log.Printf("JDK 安装失败 %s: %v", p.Name, err)
		return nil, err
	}
	log.Printf("JDK 已安装 %s -> %v (java=%v)", p.Name, out["path"], out["has_java"])
	return json.Marshal(out)
}

func handleJdkCertImport(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.JdkCertImportPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.JdkCertImport(p, downloaders...)
	if err != nil {
		return nil, err
	}
	log.Printf("JDK %s 已导入证书，别名 %s", p.Name, p.Alias)
	return json.Marshal(out)
}

func handleNacosInstall(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.NacosInstallPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.NacosInstall(p, downloaders...)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleTomcatInstall(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.TomcatInstallPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.TomcatInstall(p, downloaders...)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleNacosManage(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.NacosManagePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.NacosManage(msg.Name, p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleNacosDatabase(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.NacosDatabasePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.NacosDatabase(msg.Name, p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleBinaryServiceInstall(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.BinaryServiceInstallPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.BinaryServiceInstall(p, downloaders...)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleJdkDelete(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.JdkNamePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.JdkDelete(p)
	if err != nil {
		return nil, err
	}
	log.Printf("JDK 已删除: %s", p.Name)
	return json.Marshal(out)
}
