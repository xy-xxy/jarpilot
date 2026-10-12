package server

import (
	"fmt"
	"net/http"
	"strconv"

	"jarpilot/internal/proto"
)

func parseFileListQuery(r *http.Request) (proto.FilePathPayload, error) {
	query := r.URL.Query()
	payload := proto.FilePathPayload{Scope: query.Get("scope"), Path: query.Get("path"), Tree: query.Get("tree") == "1"}
	if raw := query.Get("offset"); raw != "" {
		var err error
		payload.Offset, err = strconv.Atoi(raw)
		if err != nil || payload.Offset < 0 || payload.Offset > 1000000 {
			return proto.FilePathPayload{}, fmt.Errorf("目录分页位置无效")
		}
	}
	return payload, nil
}
