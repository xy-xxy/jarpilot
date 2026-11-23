package agent

// Database connection and data actions.

import (
	"encoding/json"

	"jarpilot/internal/proto"
)

func handleDBList(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"conns": c.dbmgr.List()})
}

func handleDBSet(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var dc proto.DBConn
	if err := json.Unmarshal(msg.Payload, &dc); err != nil {
		return nil, err
	}
	if err := c.dbmgr.Set(dc); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"result": "ok"})
}

func handleDBRename(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.DBRenamePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	if err := c.dbmgr.Rename(p.OldName, p.Conn); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"result": "ok"})
}

func handleDBRemove(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var pp proto.DBNamePayload
	if err := json.Unmarshal(msg.Payload, &pp); err != nil {
		return nil, err
	}
	if err := c.dbmgr.RemoveExpected(pp.Name, pp.Expected); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"result": "ok"})
}

func handleDBPing(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var pp proto.DBNamePayload
	if err := json.Unmarshal(msg.Payload, &pp); err != nil {
		return nil, err
	}
	out, err := c.dbmgr.PingExpected(pp.Name, pp.Expected)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleDBQuery(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var pp proto.DBQueryPayload
	if err := json.Unmarshal(msg.Payload, &pp); err != nil {
		return nil, err
	}
	out, err := c.dbmgr.QueryExpected(pp.Name, pp.Query, pp.Expected)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleDBBatch(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var pp proto.DBQueryPayload
	if err := json.Unmarshal(msg.Payload, &pp); err != nil {
		return nil, err
	}
	out, err := c.dbmgr.QueryBatchExpected(pp.Name, pp.Query, pp.Expected)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleDBData(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var pp proto.DBDataPayload
	if err := json.Unmarshal(msg.Payload, &pp); err != nil {
		return nil, err
	}
	out, err := c.dbmgr.Data(pp)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}
