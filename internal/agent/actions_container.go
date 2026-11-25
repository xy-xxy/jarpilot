package agent

// Container service actions.

import (
	"encoding/json"
	"log"

	"jarpilot/internal/proto"
)

func handleContainerInfo(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.ContainerInfoPayload
	if len(msg.Payload) > 0 {
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
	}
	info, err := c.ContainerInfo(p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(info)
}

func handleContainerDeploy(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.ContainerDeployPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	log.Printf("收到容器部署指令: %s（镜像来源 %s）", p.Spec.Name, p.Type)
	out, err := c.ContainerDeploy(p, downloaders...)
	if err != nil {
		log.Printf("容器部署失败 %s: %v", p.Spec.Name, err)
		return nil, err
	}
	return json.Marshal(out)
}

func handleContainerUpdate(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.ContainerUpdatePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	log.Printf("收到容器镜像更新指令: %s（镜像来源 %s）", msg.Name, p.Type)
	out, err := c.ContainerUpdate(msg.Name, p, downloaders...)
	if err != nil {
		log.Printf("容器镜像更新失败 %s: %v", msg.Name, err)
		return nil, err
	}
	return json.Marshal(out)
}
