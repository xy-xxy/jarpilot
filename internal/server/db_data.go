package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"jarpilot/internal/proto"
)

func decodeDBJSON(r *http.Request, value any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("请求包含多余或不完整的 JSON 数据")
	}
	return nil
}

func (a *apiServer) handleDBData(w http.ResponseWriter, r *http.Request, nodeID, name string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("数据库数据接口只支持 GET 和 POST"))
		return
	}
	if r.Method == http.MethodPost && !canManage(a.roleOf(r)) && a.roleOf(r) != "developer" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理账号可修改数据库数据"))
		return
	}
	a.hub.mu.Lock()
	node := a.hub.nodes[nodeID]
	supported := node != nil && node.info.DBData
	dbDataV2 := node != nil && node.info.DBDataV2
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请先升级目标节点 Agent，当前节点不支持可视化数据库管理"))
		return
	}
	p := proto.DBDataPayload{Name: name}
	var err error
	if r.Method == http.MethodGet {
		err = parseDBDataRead(r, &p)
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		var body struct {
			proto.DBDataPayload
			Key   *string `json:"key"`
			Value *string `json:"value"`
		}
		err = decodeDBJSON(r, &body)
		if err == nil {
			p = body.DBDataPayload
			p.Name = name // Connection identity belongs to the route, never the body.
			if body.Key != nil {
				p.Key = *body.Key
			}
			if body.Value != nil {
				p.Value = *body.Value
			}
			switch p.Op {
			case "insert", "update":
				if p.Table == "" {
					err = fmt.Errorf("请选择数据表")
				}
			case "set", "expire":
				if body.Key == nil {
					err = fmt.Errorf("请提供 key 参数")
				}
				if p.Op == "set" && p.KeyType == "string" && body.Value == nil {
					err = fmt.Errorf("字符串键必须提供 value，空字符串也是有效值")
				}
			case "delete":
				if p.Table == "" && body.Key == nil {
					err = fmt.Errorf("请选择要删除的数据行或键")
				}
			default:
				err = fmt.Errorf("未知数据库写操作")
			}
			if p.Expected == "" {
				err = fmt.Errorf("缺少连接版本，请重新打开连接")
			}
			if (p.Op == "update" || p.Op == "delete" || p.Op == "expire") && p.RowToken == "" {
				err = fmt.Errorf("缺少数据快照，请重新读取目标后再操作")
			}
			if p.Op == "expire" && p.TTL == nil {
				err = fmt.Errorf("请提供过期时间 ttl")
			}
			if p.TTL != nil && (*p.TTL < -1 || *p.TTL == 0 || *p.TTL > 315360000) {
				err = fmt.Errorf("过期时间应为 -1（永久）或 1 至 315360000 秒")
			}
			if len(p.Filters) > 0 {
				err = fmt.Errorf("写入操作不支持筛选条件参数")
			}
		}
	}
	if err != nil {
		writeErr(w, requestErrorStatus(http.StatusBadRequest, err), err)
		return
	}
	if r.Method == http.MethodGet && !dbDataV2 && requiresDBDataV2(p) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请先升级目标节点 Agent，当前节点不支持高级筛选或总行数统计"))
		return
	}
	started := time.Now()
	data, err := a.hub.CallT(nodeID, proto.ActionDBData, "", p, 60*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var result map[string]any
	if json.Unmarshal(data, &result) != nil || result == nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("Agent 返回了无效的数据库结果"))
		return
	}
	result["elapsed_ms"] = time.Since(started).Milliseconds()
	writeJSON(w, http.StatusOK, result)
}

func isLegacyDBFilterOp(op string) bool {
	switch op {
	case "", "eq", "contains", "is_null", "not_null":
		return true
	}
	return false
}

func validDBFilterOp(op string) bool {
	if isLegacyDBFilterOp(op) {
		return true
	}
	switch op {
	case "ne", "gt", "gte", "lt", "lte", "starts_with", "ends_with":
		return true
	}
	return false
}

func requiresDBDataV2(p proto.DBDataPayload) bool {
	if p.Op == "count" || len(p.Filters) > 0 {
		return true
	}
	return !isLegacyDBFilterOp(p.FilterOp)
}

func parseDBDataRead(r *http.Request, p *proto.DBDataPayload) error {
	query := r.URL.Query()
	for key, values := range query {
		if len(values) != 1 {
			return fmt.Errorf("数据库查询参数不能重复")
		}
		switch key {
		case "op", "expected", "table", "limit", "offset", "filter_column", "filter_op", "filter_value", "filters", "sort_column", "sort_desc", "key", "pattern", "cursor":
		default:
			return fmt.Errorf("未知数据库查询参数 %q", key)
		}
		if len(values[0]) > 65536 {
			return fmt.Errorf("数据库查询参数过长")
		}
	}
	p.Op, p.Expected, p.Table = query.Get("op"), query.Get("expected"), query.Get("table")
	p.FilterColumn, p.FilterOp, p.FilterValue = query.Get("filter_column"), query.Get("filter_op"), query.Get("filter_value")
	p.SortColumn = query.Get("sort_column")
	p.Key, p.Pattern, p.Cursor = query.Get("key"), query.Get("pattern"), query.Get("cursor")
	switch p.Op {
	case "tables", "scan":
	case "schema", "rows", "count":
		if p.Table == "" {
			return fmt.Errorf("请选择数据表")
		}
	case "get":
		if _, supplied := query["key"]; !supplied {
			return fmt.Errorf("请提供 key 参数")
		}
	default:
		return fmt.Errorf("GET 只允许查询表、结构、数据、行数或 Redis 键")
	}
	for _, number := range []struct {
		key string
		dst *int
		max int
	}{{"limit", &p.Limit, 200}, {"offset", &p.Offset, 100000}} {
		if raw, exists := query[number.key]; exists {
			value, err := strconv.Atoi(raw[0])
			if err != nil || value < 0 || value > number.max || (number.key == "limit" && value == 0) {
				return fmt.Errorf("分页参数 %s 无效", number.key)
			}
			*number.dst = value
		}
	}
	if raw, exists := query["sort_desc"]; exists {
		value, err := strconv.ParseBool(raw[0])
		if err != nil {
			return fmt.Errorf("排序方向无效")
		}
		p.SortDesc = value
	}
	if !validDBFilterOp(p.FilterOp) {
		return fmt.Errorf("不支持的筛选方式")
	}
	if rawFilters, exists := query["filters"]; exists && rawFilters[0] != "" {
		decoder := json.NewDecoder(strings.NewReader(rawFilters[0]))
		decoder.DisallowUnknownFields()
		var filters []proto.DBDataFilter
		if err := decoder.Decode(&filters); err != nil {
			return fmt.Errorf("筛选条件格式无效: %w", err)
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return fmt.Errorf("筛选条件包含多余的 JSON 数据")
		}
		if filters == nil {
			return fmt.Errorf("筛选条件格式无效")
		}
		if len(filters) > 8 {
			return fmt.Errorf("筛选条件最多 8 条")
		}
		for _, f := range filters {
			if strings.TrimSpace(f.Column) == "" {
				return fmt.Errorf("筛选字段不能为空")
			}
			if !validDBFilterOp(f.Op) {
				return fmt.Errorf("不支持的筛选方式")
			}
		}
		if len(filters) > 0 && (p.FilterColumn != "" || (p.FilterOp != "" && p.FilterOp != "eq") || p.FilterValue != "") {
			return fmt.Errorf("请勿混用新版多条件筛选与旧版单字段筛选")
		}
		p.Filters = filters
	}
	return nil
}
