package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"jarpilot/internal/proto"
)

const (
	mongoQueryMaxDocs     = 500
	mongoQueryMaxCols     = 64
	mongoResponseMaxBytes = 4 << 20
	mongoCellMaxBytes     = 256 << 10
	mongoSocketTimeout    = 30 * time.Second
	mongoUsageHint        = `请输入 MongoDB JSON 命令（如 {"find":"users","filter":{},"limit":50}）或 db.集合.find({...})`
)

type mongoCommandKind int

const (
	mongoCmdRunCommand mongoCommandKind = iota
	mongoCmdListDatabases
	mongoCmdListCollections
	mongoCmdFind
	mongoCmdCount
)

type mongoParsedCommand struct {
	kind       mongoCommandKind
	command    bson.D
	collection string
	filter     bson.D
	projection bson.D
	sort       bson.D
	limit      int64
	hasLimit   bool
	skip       int64
}

type mongoCall struct {
	name string
	args []string
}

func mongoTargetDB(c proto.DBConn) string {
	db := strings.TrimSpace(c.DBName)
	if db == "" {
		return "admin"
	}
	return db
}

func isMongoAuthError(err error) bool {
	if err == nil {
		return false
	}
	var cmdErr mongo.CommandError
	if errors.As(err, &cmdErr) && (cmdErr.Code == 18 || cmdErr.Code == 11 || cmdErr.Code == 334) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "auth") || strings.Contains(msg, "usernotfound")
}

func mongoConnectOnce(ctx context.Context, c proto.DBConn, authSource string) (*mongo.Client, error) {
	hostPort := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	opts := options.Client().
		SetHosts([]string{hostPort}).
		SetConnectTimeout(sqlConnTimeout).
		SetServerSelectionTimeout(sqlConnTimeout).
		SetSocketTimeout(mongoSocketTimeout).
		SetDirect(true).
		SetMaxPoolSize(2).
		SetAppName("JarPilot")
	if c.User != "" || c.Password != "" {
		opts.SetAuth(options.Credential{
			Username:   c.User,
			Password:   c.Password,
			AuthSource: authSource,
		})
	}
	client, err := mongo.Connect(ctx, opts)
	if err != nil {
		return nil, err
	}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, err
	}
	return client, nil
}

func mongoConnectAndPing(ctx context.Context, c proto.DBConn) (*mongo.Client, error) {
	dbName := mongoTargetDB(c)
	client, err := mongoConnectOnce(ctx, c, dbName)
	if err != nil && (c.User != "" || c.Password != "") && dbName != "admin" && isMongoAuthError(err) {
		if retryClient, retryErr := mongoConnectOnce(ctx, c, "admin"); retryErr == nil {
			return retryClient, nil
		}
	}
	return client, err
}

func mongoPing(c proto.DBConn) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := time.Now()
	client, err := mongoConnectAndPing(ctx, c)
	if err != nil {
		return map[string]any{"ok": false, "error": redactSQLDataError(c, err).Error()}, nil
	}
	defer func() { _ = client.Disconnect(context.Background()) }()
	latency := time.Since(start).Milliseconds()
	ver := ""
	var buildInfo bson.M
	if err := client.Database(mongoTargetDB(c)).RunCommand(ctx, bson.D{{Key: "buildInfo", Value: 1}}).Decode(&buildInfo); err == nil {
		if s, ok := buildInfo["version"].(string); ok {
			ver = strings.TrimSpace(s)
		}
	}
	return map[string]any{
		"ok":         true,
		"latency_ms": latency,
		"version":    ver,
	}, nil
}

func mongoQuery(c proto.DBConn, query string) (result map[string]any, err error) {
	defer func() {
		if err != nil {
			err = redactSQLDataError(c, err)
		}
	}()
	parsed, err := parseMongoQuery(query)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqlSingleTimeout)
	defer cancel()
	client, err := mongoConnectAndPing(ctx, c)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Disconnect(context.Background()) }()
	return executeMongoParsed(ctx, client, mongoTargetDB(c), parsed)
}

func executeMongoParsed(ctx context.Context, client *mongo.Client, dbName string, parsed mongoParsedCommand) (map[string]any, error) {
	db := client.Database(dbName)
	switch parsed.kind {
	case mongoCmdListDatabases:
		names, err := client.ListDatabaseNames(ctx, bson.D{})
		if err != nil {
			return nil, err
		}
		sort.Strings(names)
		truncated := false
		if len(names) > mongoQueryMaxDocs {
			names, truncated = names[:mongoQueryMaxDocs], true
		}
		rows := make([][]string, len(names))
		for i, name := range names {
			rows[i] = []string{name}
		}
		return map[string]any{"columns": []string{"database"}, "rows": rows, "truncated": truncated}, nil
	case mongoCmdListCollections:
		names, err := db.ListCollectionNames(ctx, bson.D{})
		if err != nil {
			return nil, err
		}
		sort.Strings(names)
		truncated := false
		if len(names) > mongoQueryMaxDocs {
			names, truncated = names[:mongoQueryMaxDocs], true
		}
		rows := make([][]string, len(names))
		for i, name := range names {
			rows[i] = []string{name}
		}
		return map[string]any{"columns": []string{"collection"}, "rows": rows, "truncated": truncated}, nil
	case mongoCmdCount:
		n, err := db.Collection(parsed.collection).CountDocuments(ctx, parsed.filter)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"columns":   []string{"count"},
			"rows":      [][]string{{strconv.FormatInt(n, 10)}},
			"truncated": false,
		}, nil
	case mongoCmdFind:
		findOpts := options.Find()
		if len(parsed.projection) > 0 {
			findOpts.SetProjection(parsed.projection)
		}
		if len(parsed.sort) > 0 {
			findOpts.SetSort(parsed.sort)
		}
		if parsed.skip > 0 {
			findOpts.SetSkip(parsed.skip)
		}
		if parsed.hasLimit && parsed.limit <= mongoQueryMaxDocs {
			findOpts.SetLimit(parsed.limit)
		} else {
			findOpts.SetLimit(mongoQueryMaxDocs + 1)
		}
		cursor, err := db.Collection(parsed.collection).Find(ctx, parsed.filter, findOpts)
		if err != nil {
			return nil, err
		}
		defer func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = cursor.Close(cleanupCtx)
		}()
		var docs []bson.D
		for cursor.Next(ctx) {
			var doc bson.D
			if err := cursor.Decode(&doc); err != nil {
				return nil, err
			}
			docs = append(docs, doc)
			if len(docs) > mongoQueryMaxDocs {
				break
			}
		}
		if err := cursor.Err(); err != nil {
			return nil, err
		}
		truncated := false
		if len(docs) > mongoQueryMaxDocs {
			docs, truncated = docs[:mongoQueryMaxDocs], true
		}
		return formatMongoDocuments(docs, truncated), nil
	case mongoCmdRunCommand:
		var resp bson.D
		if err := db.RunCommand(ctx, parsed.command).Decode(&resp); err != nil {
			return nil, err
		}
		if cursorDoc, hasCursor := mongoLookupDoc(resp, "cursor"); hasCursor {
			if docs, cursorID, collName, ok := parseMongoCursorDoc(cursorDoc); ok {
				for cursorID != 0 && len(docs) <= mongoQueryMaxDocs && collName != "" {
					batch := mongoQueryMaxDocs + 1 - len(docs)
					var moreResp bson.D
					if err := db.RunCommand(ctx, bson.D{
						{Key: "getMore", Value: cursorID},
						{Key: "collection", Value: collName},
						{Key: "batchSize", Value: batch},
					}).Decode(&moreResp); err != nil {
						break
					}
					moreCursor, ok := mongoLookupDoc(moreResp, "cursor")
					if !ok {
						break
					}
					nextDocs, nextID, _, ok := parseMongoCursorDoc(moreCursor)
					if !ok {
						break
					}
					docs = append(docs, nextDocs...)
					cursorID = nextID
					if len(nextDocs) == 0 {
						break
					}
				}
				if cursorID != 0 && collName != "" {
					cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					_ = db.RunCommand(cleanupCtx, bson.D{
						{Key: "killCursors", Value: collName},
						{Key: "cursors", Value: bson.A{cursorID}},
					}).Err()
					cancel()
				}
				truncated := false
				if len(docs) > mongoQueryMaxDocs {
					docs, truncated = docs[:mongoQueryMaxDocs], true
				}
				return formatMongoDocuments(docs, truncated), nil
			}
		}
		return formatMongoSingleDoc(resp), nil
	default:
		return nil, fmt.Errorf("%s", mongoUsageHint)
	}
}

func parseMongoQuery(raw string) (mongoParsedCommand, error) {
	trimmed := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(raw), ";"))
	if trimmed == "" {
		return mongoParsedCommand{}, fmt.Errorf("%s", mongoUsageHint)
	}
	if strings.HasPrefix(trimmed, "{") {
		if !json.Valid([]byte(trimmed)) {
			return mongoParsedCommand{}, fmt.Errorf("MongoDB JSON 命令格式无效；%s", mongoUsageHint)
		}
		var cmd bson.D
		if err := bson.UnmarshalExtJSON([]byte(trimmed), false, &cmd); err != nil {
			return mongoParsedCommand{}, fmt.Errorf("MongoDB JSON 命令解析失败: %v", err)
		}
		if len(cmd) == 0 {
			return mongoParsedCommand{}, fmt.Errorf("MongoDB JSON 命令不能为空对象")
		}
		return mongoParsedCommand{kind: mongoCmdRunCommand, command: cmd}, nil
	}
	fields := strings.Fields(strings.ToLower(trimmed))
	if len(fields) == 2 && fields[0] == "show" {
		switch fields[1] {
		case "dbs", "databases":
			return mongoParsedCommand{kind: mongoCmdListDatabases}, nil
		case "collections", "tables":
			return mongoParsedCommand{kind: mongoCmdListCollections}, nil
		}
	}
	if !strings.HasPrefix(trimmed, "db.") {
		return mongoParsedCommand{}, fmt.Errorf("%s", mongoUsageHint)
	}
	if strings.HasPrefix(trimmed, "db.getCollectionNames") {
		tail := strings.TrimSpace(strings.TrimPrefix(trimmed, "db.getCollectionNames"))
		if strings.HasPrefix(tail, "(") && strings.HasSuffix(tail, ")") && strings.TrimSpace(tail[1:len(tail)-1]) == "" {
			return mongoParsedCommand{kind: mongoCmdListCollections}, nil
		}
		return mongoParsedCommand{}, fmt.Errorf("%s", mongoUsageHint)
	}
	var coll, chainStr string
	if strings.HasPrefix(trimmed, "db.getCollection(") {
		args, rest, err := parseMongoParenArgs(trimmed[len("db.getCollection"):])
		if err != nil || len(args) != 1 {
			return mongoParsedCommand{}, fmt.Errorf("%s", mongoUsageHint)
		}
		coll, err = unquoteMongoString(args[0])
		if err != nil {
			return mongoParsedCommand{}, fmt.Errorf("%s", mongoUsageHint)
		}
		rest = strings.TrimSpace(rest)
		if !strings.HasPrefix(rest, ".") {
			return mongoParsedCommand{}, fmt.Errorf("%s", mongoUsageHint)
		}
		chainStr = strings.TrimSpace(rest[1:])
	} else {
		rest := trimmed[3:]
		openParen := strings.IndexByte(rest, '(')
		if openParen <= 0 {
			return mongoParsedCommand{}, fmt.Errorf("%s", mongoUsageHint)
		}
		head := rest[:openParen]
		dot := strings.LastIndexByte(head, '.')
		if dot <= 0 || dot == len(head)-1 {
			return mongoParsedCommand{}, fmt.Errorf("%s", mongoUsageHint)
		}
		coll = strings.TrimSpace(head[:dot])
		chainStr = strings.TrimSpace(rest[dot+1:])
	}
	if err := validateMongoCollectionName(coll); err != nil {
		return mongoParsedCommand{}, err
	}
	calls, err := splitMongoCallChain(chainStr)
	if err != nil || len(calls) == 0 {
		if err != nil {
			return mongoParsedCommand{}, err
		}
		return mongoParsedCommand{}, fmt.Errorf("%s", mongoUsageHint)
	}
	first := calls[0]
	switch first.name {
	case "find", "findOne":
		if len(first.args) > 2 {
			return mongoParsedCommand{}, fmt.Errorf("%s 最多接受 filter 与 projection 两个 JSON 参数", first.name)
		}
		filter := bson.D{}
		if len(first.args) >= 1 {
			if filter, err = parseMongoBSONDoc(first.args[0]); err != nil {
				return mongoParsedCommand{}, fmt.Errorf("解析 filter 参数失败: %v", err)
			}
		}
		var proj bson.D
		if len(first.args) == 2 {
			if proj, err = parseMongoBSONDoc(first.args[1]); err != nil {
				return mongoParsedCommand{}, fmt.Errorf("解析 projection 参数失败: %v", err)
			}
		}
		out := mongoParsedCommand{
			kind:       mongoCmdFind,
			collection: coll,
			filter:     filter,
			projection: proj,
		}
		if first.name == "findOne" {
			if len(calls) > 1 {
				return mongoParsedCommand{}, fmt.Errorf("findOne 不支持后续链式修饰符")
			}
			out.limit, out.hasLimit = 1, true
			return out, nil
		}
		for _, mod := range calls[1:] {
			switch mod.name {
			case "limit":
				if len(mod.args) != 1 {
					return mongoParsedCommand{}, fmt.Errorf(".limit(N) 需要 1 个正整数参数")
				}
				n, err := strconv.ParseInt(strings.TrimSpace(mod.args[0]), 10, 64)
				if err != nil || n < 1 {
					return mongoParsedCommand{}, fmt.Errorf(".limit(N) 参数须为正整数")
				}
				out.limit, out.hasLimit = n, true
			case "skip":
				if len(mod.args) != 1 {
					return mongoParsedCommand{}, fmt.Errorf(".skip(N) 需要 1 个非负整数参数")
				}
				n, err := strconv.ParseInt(strings.TrimSpace(mod.args[0]), 10, 64)
				if err != nil || n < 0 {
					return mongoParsedCommand{}, fmt.Errorf(".skip(N) 参数须为非负整数")
				}
				out.skip = n
			case "sort":
				if len(mod.args) != 1 {
					return mongoParsedCommand{}, fmt.Errorf(".sort({...}) 需要 1 个 JSON 对象参数")
				}
				sortDoc, err := parseMongoBSONDoc(mod.args[0])
				if err != nil || len(sortDoc) == 0 {
					return mongoParsedCommand{}, fmt.Errorf(".sort({...}) 参数须为非空 JSON 对象")
				}
				out.sort = sortDoc
			default:
				return mongoParsedCommand{}, fmt.Errorf("不支持链式调用 .%s()，支持 .sort({...})、.limit(N)、.skip(N)", mod.name)
			}
		}
		return out, nil
	case "countDocuments", "count":
		if len(calls) > 1 {
			return mongoParsedCommand{}, fmt.Errorf("%s 不支持链式修饰符", first.name)
		}
		if len(first.args) > 1 {
			return mongoParsedCommand{}, fmt.Errorf("%s 最多接受 1 个 filter JSON 参数", first.name)
		}
		filter := bson.D{}
		if len(first.args) == 1 {
			if filter, err = parseMongoBSONDoc(first.args[0]); err != nil {
				return mongoParsedCommand{}, fmt.Errorf("解析 filter 参数失败: %v", err)
			}
		}
		return mongoParsedCommand{kind: mongoCmdCount, collection: coll, filter: filter}, nil
	default:
		return mongoParsedCommand{}, fmt.Errorf("不支持 db.%s.%s(...)；%s", coll, first.name, mongoUsageHint)
	}
}

func validateMongoCollectionName(coll string) error {
	if coll == "" || strings.HasPrefix(coll, "$") || strings.HasPrefix(coll, ".") || strings.HasSuffix(coll, ".") {
		return fmt.Errorf("MongoDB 集合名称无效")
	}
	if strings.IndexFunc(coll, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r) || strings.ContainsRune(`"'()[]{};`, r)
	}) >= 0 {
		return fmt.Errorf("MongoDB 集合名称无效")
	}
	return nil
}

func unquoteMongoString(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) < 2 {
		return "", fmt.Errorf("invalid quoted string")
	}
	if raw[0] == '"' && raw[len(raw)-1] == '"' {
		var out string
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return "", err
		}
		return out, nil
	}
	if raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		inner := raw[1 : len(raw)-1]
		inner = strings.ReplaceAll(inner, `\'`, `'`)
		inner = strings.ReplaceAll(inner, `\\`, `\`)
		return inner, nil
	}
	return "", fmt.Errorf("expected quoted string")
}

func parseMongoBSONDoc(raw string) (bson.D, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") || !strings.HasSuffix(trimmed, "}") || !json.Valid([]byte(trimmed)) {
		return nil, fmt.Errorf("参数须为合法 JSON 对象（键名与字符串请使用双引号）")
	}
	var doc bson.D
	if err := bson.UnmarshalExtJSON([]byte(trimmed), false, &doc); err != nil {
		return nil, err
	}
	if doc == nil {
		doc = bson.D{}
	}
	return doc, nil
}

func splitMongoCallChain(s string) ([]mongoCall, error) {
	var calls []mongoCall
	rest := strings.TrimSpace(s)
	for rest != "" {
		openIdx := strings.IndexByte(rest, '(')
		if openIdx <= 0 {
			return nil, fmt.Errorf("%s", mongoUsageHint)
		}
		name := strings.TrimSpace(rest[:openIdx])
		for _, r := range name {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
				return nil, fmt.Errorf("%s", mongoUsageHint)
			}
		}
		args, after, err := parseMongoParenArgs(rest[openIdx:])
		if err != nil {
			return nil, err
		}
		calls = append(calls, mongoCall{name: name, args: args})
		rest = strings.TrimSpace(after)
		if rest == "" {
			break
		}
		if !strings.HasPrefix(rest, ".") {
			return nil, fmt.Errorf("MongoDB 命令语法无效；%s", mongoUsageHint)
		}
		rest = strings.TrimSpace(rest[1:])
		if rest == "" {
			return nil, fmt.Errorf("MongoDB 命令末尾缺少方法名")
		}
	}
	return calls, nil
}

// parseMongoParenArgs parses "(arg1, arg2)..." returning raw top-level args and trailing text.
func parseMongoParenArgs(s string) ([]string, string, error) {
	if !strings.HasPrefix(s, "(") {
		return nil, "", fmt.Errorf("缺少左括号")
	}
	var stack []byte
	var quote byte
	var args []string
	argStart := 1
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case '(':
			stack = append(stack, ')')
		case '{':
			stack = append(stack, '}')
		case '[':
			stack = append(stack, ']')
		case ')', '}', ']':
			if len(stack) == 0 || stack[len(stack)-1] != ch {
				return nil, "", fmt.Errorf("MongoDB 命令括号不匹配")
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				inside := s[1:i]
				if strings.TrimSpace(inside) != "" {
					part := strings.TrimSpace(s[argStart:i])
					if part == "" {
						return nil, "", fmt.Errorf("MongoDB 命令包含空参数")
					}
					args = append(args, part)
				} else if len(args) > 0 {
					return nil, "", fmt.Errorf("MongoDB 命令包含空参数")
				}
				return args, s[i+1:], nil
			}
		case ',':
			if len(stack) == 1 {
				part := strings.TrimSpace(s[argStart:i])
				if part == "" {
					return nil, "", fmt.Errorf("MongoDB 命令包含空参数")
				}
				args = append(args, part)
				argStart = i + 1
			}
		}
	}
	return nil, "", fmt.Errorf("MongoDB 命令引号或括号未闭合")
}

func mongoLookupDoc(doc bson.D, key string) (bson.D, bool) {
	for _, elem := range doc {
		if elem.Key == key {
			if sub, ok := elem.Value.(bson.D); ok {
				return sub, true
			}
		}
	}
	return nil, false
}

func parseMongoCursorDoc(cursorDoc bson.D) (docs []bson.D, cursorID int64, collName string, ok bool) {
	var batch bson.A
	hasBatch := false
	for _, elem := range cursorDoc {
		switch elem.Key {
		case "firstBatch", "nextBatch":
			if arr, valid := elem.Value.(bson.A); valid {
				batch, hasBatch = arr, true
			}
		case "id":
			switch v := elem.Value.(type) {
			case int64:
				cursorID = v
			case int32:
				cursorID = int64(v)
			}
		case "ns":
			if ns, valid := elem.Value.(string); valid {
				if dot := strings.IndexByte(ns, '.'); dot >= 0 && dot+1 < len(ns) {
					collName = ns[dot+1:]
				}
			}
		}
	}
	if !hasBatch {
		return nil, 0, "", false
	}
	docs = make([]bson.D, 0, len(batch))
	for _, item := range batch {
		switch d := item.(type) {
		case bson.D:
			docs = append(docs, d)
		default:
			docs = append(docs, bson.D{{Key: "value", Value: item}})
		}
	}
	return docs, cursorID, collName, true
}

func formatMongoDocuments(docs []bson.D, truncated bool) map[string]any {
	if len(docs) == 0 {
		return map[string]any{
			"columns":   []string{"结果"},
			"rows":      [][]string{},
			"truncated": false,
			"text":      "0 条文档",
		}
	}
	if len(docs) > mongoQueryMaxDocs {
		docs = docs[:mongoQueryMaxDocs]
		truncated = true
	}
	hasID := false
	seen := map[string]bool{}
	var otherCols []string
	for _, doc := range docs {
		for _, elem := range doc {
			if elem.Key == "_id" {
				hasID = true
				continue
			}
			if !seen[elem.Key] {
				seen[elem.Key] = true
				otherCols = append(otherCols, elem.Key)
			}
		}
	}
	sort.Strings(otherCols)
	var cols []string
	if hasID {
		cols = append(cols, "_id")
	}
	for _, k := range otherCols {
		if len(cols) >= mongoQueryMaxCols {
			break
		}
		cols = append(cols, k)
	}
	if len(cols) == 0 {
		cols = []string{"_doc"}
	}
	colIndex := make(map[string]int, len(cols))
	for i, k := range cols {
		colIndex[k] = i
	}
	rows := make([][]string, 0, len(docs))
	usedBytes := 0
	for _, doc := range docs {
		row := make([]string, len(cols))
		if len(doc) == 0 && len(cols) == 1 && cols[0] == "_doc" {
			row[0] = "{}"
		}
		for _, elem := range doc {
			idx, exists := colIndex[elem.Key]
			if !exists {
				continue
			}
			cell, cellTrunc := formatMongoCell(elem.Value)
			if cellTrunc {
				truncated = true
			}
			row[idx] = cell
		}
		rowBytes := 0
		for _, cell := range row {
			rowBytes += len(cell)
		}
		if len(rows) > 0 && usedBytes+rowBytes > mongoResponseMaxBytes {
			truncated = true
			break
		}
		hitResponseCap := false
		if len(rows) == 0 && rowBytes > mongoResponseMaxBytes {
			truncated = true
			hitResponseCap = true
			firstRowBytes := 0
			const ellipsis = "…"
			for c := range row {
				nonEmptyAfter := 0
				for j := c + 1; j < len(row); j++ {
					if row[j] != "" {
						nonEmptyAfter++
					}
				}
				budget := mongoResponseMaxBytes - firstRowBytes - nonEmptyAfter*len(ellipsis)
				if len(row[c]) <= budget {
					firstRowBytes += len(row[c])
					continue
				}
				if budget >= len(ellipsis) {
					cut := budget - len(ellipsis)
					for cut > 0 && !utf8.RuneStart(row[c][cut]) {
						cut--
					}
					row[c] = row[c][:cut] + ellipsis
				} else if mongoResponseMaxBytes-firstRowBytes >= len(ellipsis) {
					row[c] = ellipsis
				} else {
					row[c] = ""
				}
				firstRowBytes += len(row[c])
			}
			rowBytes = firstRowBytes
		}
		usedBytes += rowBytes
		rows = append(rows, row)
		if hitResponseCap {
			break
		}
	}
	return map[string]any{
		"columns":   cols,
		"rows":      rows,
		"truncated": truncated,
	}
}

func formatMongoCell(v any) (string, bool) {
	var out string
	switch x := v.(type) {
	case nil, primitive.Null:
		out = "(null)"
	case string:
		out = x
	case bool:
		out = strconv.FormatBool(x)
	case int:
		out = strconv.Itoa(x)
	case int32:
		out = strconv.FormatInt(int64(x), 10)
	case int64:
		out = strconv.FormatInt(x, 10)
	case float64:
		out = strconv.FormatFloat(x, 'g', -1, 64)
	case primitive.ObjectID:
		out = x.Hex()
	case primitive.DateTime:
		out = x.Time().UTC().Format("2006-01-02T15:04:05.000Z")
	case primitive.Decimal128:
		out = x.String()
	case primitive.Timestamp:
		out = fmt.Sprintf("Timestamp(%d, %d)", x.T, x.I)
	case bson.D:
		if raw, err := bson.MarshalExtJSON(x, false, false); err == nil {
			out = string(raw)
		} else {
			out = fmt.Sprintf("%v", x)
		}
	default:
		if raw, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: x}}, false, false); err == nil {
			s := string(raw)
			if strings.HasPrefix(s, `{"v":`) && strings.HasSuffix(s, "}") {
				out = s[5 : len(s)-1]
			} else {
				out = s
			}
		} else {
			out = fmt.Sprintf("%v", x)
		}
	}
	if len(out) > mongoCellMaxBytes {
		cut := mongoCellMaxBytes
		for cut > 0 && !utf8.RuneStart(out[cut]) {
			cut--
		}
		return out[:cut] + "…", true
	}
	return out, false
}

func formatMongoSingleDoc(doc bson.D) map[string]any {
	raw, err := bson.MarshalExtJSONIndent(doc, false, false, "", "  ")
	if err != nil {
		raw, _ = json.MarshalIndent(doc, "", "  ")
	}
	text := string(raw)
	if len(text) > mongoResponseMaxBytes {
		cut := mongoResponseMaxBytes
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + "\n...(结果已截断)"
	}
	return map[string]any{"text": text}
}
