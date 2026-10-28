package agent

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"jarpilot/internal/proto"
)

const (
	redisDataMaxEntries = 200
	redisDataMaxBytes   = 1 << 20
	redisDataMaxKey     = 4096
	redisDataMaxTTL     = 315360000
)

type redisKeySnapshot struct {
	Type      string
	ExpiresAt string
	Data      []string
}

// A bounded, atomic read supplies both the visible value and its comparison
// snapshot. SCAN COUNT is only a hint; collection replies are bounded again here.
const redisSnapshotScript = `
local k, maximum, bytes = KEYS[1], tonumber(ARGV[1]), tonumber(ARGV[2])
local typ = redis.call('TYPE', k).ok
local ttl = redis.call('PTTL', k)
local clock = redis.call('TIME')
local expiry = ttl
if ttl >= 0 then expiry = tonumber(clock[1])*1000 + math.floor(tonumber(clock[2])/1000) + ttl end
local total, truncated, data, used = 0, 0, {}, 0
local function add(items, stride, seen)
  for i=1,#items,stride do
    local identity = items[i]
    if not seen or not seen[identity] then
      local amount = 0
      for j=0,stride-1 do amount = amount + #items[i+j] end
      if #data/stride >= maximum or used+amount > bytes then truncated=1; return false end
      for j=0,stride-1 do table.insert(data,items[i+j]) end
      used = used+amount
      if seen then seen[identity]=true end
    end
  end
  return true
end
if typ == 'string' then
  total = redis.call('STRLEN',k)
  if total > bytes then truncated=1; data={redis.call('GETRANGE',k,0,bytes-1)} else data={redis.call('GET',k)} end
elseif typ == 'list' then
  total=redis.call('LLEN',k); add(redis.call('LRANGE',k,0,maximum-1),1,nil)
elseif typ == 'zset' then
  total=redis.call('ZCARD',k); add(redis.call('ZRANGE',k,0,maximum-1,'WITHSCORES'),2,nil)
elseif typ == 'hash' or typ == 'set' then
  local cardinal, scan, stride = 'HLEN','HSCAN',2
  if typ == 'set' then cardinal='SCARD';scan='SSCAN';stride=1 end
  total=redis.call(cardinal,k)
  local cursor, seen, rounds = '0',{},0
  repeat
    local page=redis.call(scan,k,cursor,'COUNT',maximum)
    cursor=page[1];rounds=rounds+1
    if not add(page[2],stride,seen) then break end
  until cursor=='0' or #data/stride>=maximum or rounds>=32
  if #data/stride<total then truncated=1 end
end
if typ~='string' and total>maximum then truncated=1 end
if expiry>9007199254740991 then truncated=1 end
return {typ,string.format('%.0f',ttl),string.format('%.0f',expiry),tostring(total),tostring(truncated),data}
`

// Build replacement values under a random temporary key, then RENAME only
// after construction succeeds. Redis Lua errors do not roll back earlier writes:
// deleting the original first would lose it on an ACL/OOM/argument error.
const redisMutationScript = `
local k,tmp=KEYS[1],KEYS[2]
local operation,oldType,oldExpiry,newType,ttl=ARGV[1],ARGV[2],tonumber(ARGV[3]),ARGV[5],ARGV[7]
local old,new=cjson.decode(ARGV[4]),cjson.decode(ARGV[6])
local typ=redis.call('TYPE',k).ok
local function conflict() return redis.error_reply('JARPILOT_CONFLICT key changed; read it again') end
if typ~=oldType then return conflict() end
local remaining=redis.call('PTTL',k)
local clock=redis.call('TIME')
local expiry=remaining
if remaining>=0 then expiry=tonumber(clock[1])*1000+math.floor(tonumber(clock[2])/1000)+remaining end
if (oldExpiry<0 and expiry~=oldExpiry) or (oldExpiry>=0 and (expiry<0 or math.abs(expiry-oldExpiry)>2)) then return conflict() end
if typ=='string' then
  if redis.call('STRLEN',k)~=#old[1] or redis.call('GET',k)~=old[1] then return conflict() end
elseif typ=='hash' then
  if redis.call('HLEN',k)~=#old/2 then return conflict() end
  for i=1,#old,2 do
    if redis.call('HSTRLEN',k,old[i])~=#old[i+1] or redis.call('HGET',k,old[i])~=old[i+1] then return conflict() end
  end
elseif typ=='list' then
  if redis.call('LLEN',k)~=#old then return conflict() end
  local current=redis.call('LRANGE',k,0,#old-1)
  for i=1,#old do if current[i]~=old[i] then return conflict() end end
elseif typ=='set' then
  if redis.call('SCARD',k)~=#old then return conflict() end
  for i=1,#old do if redis.call('SISMEMBER',k,old[i])~=1 then return conflict() end end
elseif typ=='zset' then
  if redis.call('ZCARD',k)~=#old/2 then return conflict() end
  for i=1,#old,2 do if redis.call('ZSCORE',k,old[i])~=old[i+1] then return conflict() end end
elseif typ~='none' then return redis.error_reply('Unsupported Redis key type') end
if operation=='delete' then return redis.call('DEL',k) end
if operation=='expire' then
  if ttl=='-1' then redis.call('PERSIST',k) else redis.call('EXPIRE',k,ttl) end
  return 1
end
if redis.call('EXISTS',tmp)~=0 then return redis.error_reply('Temporary key collision; retry') end
if ttl=='keep' and remaining==0 then return conflict() end
local permission=redis.pcall('PEXPIRE',tmp,60000)
if type(permission)=='table' and permission.err then return permission end
permission=redis.pcall('DEL',tmp)
if type(permission)=='table' and permission.err then return permission end
local created=false
local function run(...)
  local result=redis.pcall(...)
  if type(result)=='table' and result.err then
    redis.pcall('DEL',tmp)
    return result
  end
  if not created then
    created=true
    local expiration=redis.pcall('PEXPIRE',tmp,60000)
    if type(expiration)=='table' and expiration.err then redis.pcall('DEL',tmp);return expiration end
  end
  return nil
end
local err
if newType=='string' then err=run('SET',tmp,new[1])
elseif newType=='hash' then for i=1,#new,2 do err=run('HSET',tmp,new[i],new[i+1]);if err then break end end
elseif newType=='list' then for i=1,#new do err=run('RPUSH',tmp,new[i]);if err then break end end
elseif newType=='set' then for i=1,#new do err=run('SADD',tmp,new[i]);if err then break end end
elseif newType=='zset' then for i=1,#new,2 do err=run('ZADD',tmp,new[i+1],new[i]);if err then break end end
else return redis.error_reply('Unsupported Redis replacement type') end
if err then return err end
if ttl=='keep' then
  if remaining>0 then err=run('PEXPIRE',tmp,remaining) else err=run('PERSIST',tmp) end
elseif ttl=='-1' then err=run('PERSIST',tmp)
else err=run('EXPIRE',tmp,ttl) end
if err then return err end
err=run('RENAME',tmp,k)
if err then return err end
return 1
`

func (m *DBManager) RedisData(p proto.DBDataPayload) (map[string]any, error) {
	unlock := m.lockDBData(p.Name)
	defer unlock()
	write := p.Op == "set" || p.Op == "delete" || p.Op == "expire"
	if p.Op != "scan" && p.Op != "get" && !write {
		return nil, fmt.Errorf("不支持的 Redis 可视化操作 %q", p.Op)
	}
	cfg, revision, err := m.getDataConn(p.Name, p.Expected, write)
	if err != nil {
		return nil, err
	}
	if cfg.Type != "redis" {
		return nil, fmt.Errorf("该连接不是 Redis")
	}
	if !utf8.ValidString(p.Key) || len(p.Key) > redisDataMaxKey {
		return nil, fmt.Errorf("Redis 键必须是有效 UTF-8 且不超过 %d 字节", redisDataMaxKey)
	}
	if p.Op == "scan" {
		return redisDataScan(cfg, p, revision)
	}
	if p.Op == "get" {
		return m.redisDataGet(cfg, p.Key, revision)
	}
	if p.TTL != nil && (*p.TTL == 0 || *p.TTL < -1 || *p.TTL > redisDataMaxTTL) {
		return nil, fmt.Errorf("TTL 必须是 1 至 %d 秒或 -1（永不过期）；0 不允许", redisDataMaxTTL)
	}
	if p.Op == "expire" && p.TTL == nil {
		return nil, fmt.Errorf("请明确填写 TTL")
	}
	var next []string
	if p.Op == "set" {
		next, err = redisReplacement(p)
		if err != nil {
			return nil, err
		}
	}
	snapshot := redisKeySnapshot{Type: "none", ExpiresAt: "-2", Data: []string{}}
	if p.RowToken != "" {
		value, err := m.takeDBDataToken(p.RowToken, p.Name, revision, "redis-key", p.Key)
		if err != nil {
			return nil, err
		}
		var ok bool
		snapshot, ok = value.(redisKeySnapshot)
		if !ok {
			return nil, fmt.Errorf("Redis 键凭据类型无效，请重新读取")
		}
	} else if p.Op != "set" {
		return nil, fmt.Errorf("请先读取当前键，再执行删除或 TTL 修改")
	}
	oldJSON, err := json.Marshal(snapshot.Data)
	if err != nil {
		return nil, err
	}
	if next == nil {
		next = []string{}
	}
	newJSON, err := json.Marshal(next)
	if err != nil {
		return nil, err
	}
	ttl := "keep"
	if p.TTL != nil {
		ttl = strconv.FormatInt(*p.TTL, 10)
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	temporary := p.Key + "\x00jarpilot-" + hex.EncodeToString(random[:])
	rc, err := redisConnect(cfg)
	if err != nil {
		return nil, err
	}
	defer rc.close()
	// TIME can be combined with writes on older Redis versions using command
	// replication; supported Redis versions expose replicate_commands in Lua.
	script := "if redis.replicate_commands then redis.replicate_commands() end\n" + redisMutationScript
	args := []string{"EVAL", script, "1", p.Key}
	if p.Op == "set" {
		args[2] = "2"
		args = append(args, temporary)
	}
	args = append(args, p.Op, snapshot.Type, snapshot.ExpiresAt, string(oldJSON), p.KeyType, string(newJSON), ttl)
	_, err = rc.doValue(args...)
	if err != nil {
		if strings.Contains(err.Error(), "JARPILOT_CONFLICT") {
			return nil, fmt.Errorf("Redis 键内容或过期时间已变化，未执行修改，请重新读取")
		}
		return nil, fmt.Errorf("Redis 修改失败，请重新读取后重试: %w", err)
	}
	return map[string]any{"result": "ok", "key": p.Key, "expected": revision}, nil
}

func redisDataScan(cfg proto.DBConn, p proto.DBDataPayload, revision string) (map[string]any, error) {
	cursor := p.Cursor
	if cursor == "" {
		cursor = "0"
	}
	if _, err := strconv.ParseUint(cursor, 10, 64); err != nil || strings.IndexFunc(cursor, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return nil, fmt.Errorf("Redis SCAN 游标无效")
	}
	if len(p.Pattern) > redisDataMaxKey || !utf8.ValidString(p.Pattern) {
		return nil, fmt.Errorf("Redis 搜索表达式过长或不是有效 UTF-8")
	}
	pattern := p.Pattern
	if pattern == "" {
		pattern = "*"
	}
	limit := p.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > redisDataMaxEntries {
		limit = redisDataMaxEntries
	}
	rc, err := redisConnect(cfg)
	if err != nil {
		return nil, err
	}
	defer rc.close()
	reply, err := rc.doValue("SCAN", cursor, "MATCH", pattern, "COUNT", strconv.Itoa(limit))
	if err != nil {
		return nil, err
	}
	if reply.kind != '*' || len(reply.array) != 2 || reply.array[1].kind != '*' {
		return nil, fmt.Errorf("Redis SCAN 回复格式错误")
	}
	if _, err := strconv.ParseUint(reply.array[0].text, 10, 64); err != nil {
		return nil, fmt.Errorf("Redis SCAN 返回了无效游标")
	}
	keys, seen, skipped, keyBytes := []map[string]any{}, map[string]bool{}, 0, 0
	for _, item := range reply.array[1].array {
		if item.kind != '$' || item.isNil {
			return nil, fmt.Errorf("Redis SCAN 键格式错误")
		}
		if !utf8.ValidString(item.text) || len(item.text) > redisDataMaxKey {
			skipped++
			continue
		}
		if !seen[item.text] {
			keyBytes += len(item.text)
			if keyBytes > redisDataMaxBytes {
				return nil, fmt.Errorf("本次 SCAN 返回的键名总量超过 1 MiB，请缩小读取数量或使用更精确的匹配表达式")
			}
			keys = append(keys, map[string]any{"key": item.text})
			seen[item.text] = true
		}
	}
	return map[string]any{"keys": keys, "cursor": reply.array[0].text, "expected": revision, "skipped_binary_or_large_keys": skipped}, nil
}

func (m *DBManager) redisDataGet(cfg proto.DBConn, key, revision string) (map[string]any, error) {
	rc, err := redisConnect(cfg)
	if err != nil {
		return nil, err
	}
	defer rc.close()
	reply, err := rc.doValue("EVAL", redisSnapshotScript, "1", key, strconv.Itoa(redisDataMaxEntries), strconv.Itoa(redisDataMaxBytes))
	if err != nil {
		return nil, err
	}
	if reply.kind != '*' || len(reply.array) != 6 || reply.array[5].kind != '*' {
		return nil, fmt.Errorf("Redis 键读取回复格式错误")
	}
	typ := reply.array[0].text
	pttl, err := strconv.ParseInt(reply.array[1].text, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("Redis TTL 回复格式错误")
	}
	total, err := strconv.ParseInt(reply.array[3].text, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("Redis 键大小回复格式错误")
	}
	data := []string{}
	binary := false
	for _, item := range reply.array[5].array {
		if item.kind != '$' || item.isNil {
			return nil, fmt.Errorf("Redis 值回复格式错误")
		}
		data = append(data, item.text)
		binary = binary || !utf8.ValidString(item.text)
	}
	truncated := reply.array[4].text != "0"
	supported := typ == "string" || typ == "hash" || typ == "list" || typ == "set" || typ == "zset"
	ttl := pttl
	if ttl >= 0 {
		ttl /= 1000
	}
	entries := []proto.DBRedisEntry{}
	out := map[string]any{"key": key, "key_type": typ, "exists": typ != "none", "ttl": ttl, "value": "", "entries": entries,
		"size": total, "truncated": truncated, "binary": binary, "expected": revision, "row_token": "", "read_only": truncated || binary || !supported}
	if binary {
		out["warning"] = "值含二进制内容，只读显示 Base64；可视化编辑不可用"
		encoded := make([]string, len(data))
		for i, value := range data {
			encoded[i] = base64.StdEncoding.EncodeToString([]byte(value))
		}
		out["base64_values"] = encoded
	} else if typ == "string" && len(data) == 1 {
		out["value"] = data[0]
	} else if typ == "hash" || typ == "zset" {
		if len(data)%2 != 0 {
			return nil, fmt.Errorf("Redis 集合回复缺少字段或分数")
		}
		for i := 0; i < len(data); i += 2 {
			if typ == "hash" {
				entries = append(entries, proto.DBRedisEntry{Field: data[i], Value: data[i+1]})
			} else {
				entries = append(entries, proto.DBRedisEntry{Value: data[i], Score: data[i+1]})
			}
		}
	} else if typ == "list" || typ == "set" {
		for _, value := range data {
			entries = append(entries, proto.DBRedisEntry{Value: value})
		}
	}
	out["entries"] = entries
	if truncated {
		out["warning"] = "只显示前 200 项或 1 MiB 内容，不能编辑、删除或修改 TTL；请使用原命令功能处理大键"
	} else if !supported && typ != "none" {
		out["warning"] = "该 Redis 类型仅支持查看类型和 TTL，可使用原命令功能管理"
	}
	if supported && !truncated && !binary {
		snapshot := redisKeySnapshot{Type: typ, ExpiresAt: reply.array[2].text, Data: data}
		token, err := m.issueDBDataToken(cfg.Name, revision, "redis-key", key, snapshot)
		if err != nil {
			out["read_only"] = true
			out["warning"] = "已读取内容，但无法生成安全编辑凭据，仅可查看：" + err.Error()
			return out, nil
		}
		out["row_token"] = token
	}
	return out, nil
}

func redisReplacement(p proto.DBDataPayload) ([]string, error) {
	if p.KeyType == "string" {
		if len(p.Entries) != 0 || len(p.Value) > redisDataMaxBytes || !utf8.ValidString(p.Value) {
			return nil, fmt.Errorf("字符串值必须是有效 UTF-8，且不超过 1 MiB")
		}
		return []string{p.Value}, nil
	}
	if p.KeyType != "hash" && p.KeyType != "list" && p.KeyType != "set" && p.KeyType != "zset" {
		return nil, fmt.Errorf("请选择 string/hash/list/set/zset 类型")
	}
	if p.Value != "" || len(p.Entries) == 0 || len(p.Entries) > redisDataMaxEntries {
		return nil, fmt.Errorf("集合需提供 1 至 %d 项；空集合请删除键", redisDataMaxEntries)
	}
	data, seen, bytes := []string{}, map[string]bool{}, 0
	for _, entry := range p.Entries {
		if !utf8.ValidString(entry.Field) || !utf8.ValidString(entry.Value) || !utf8.ValidString(entry.Score) {
			return nil, fmt.Errorf("集合字段和值必须是有效 UTF-8")
		}
		bytes += len(entry.Field) + len(entry.Value) + len(entry.Score)
		if bytes > redisDataMaxBytes {
			return nil, fmt.Errorf("集合总文本超过 1 MiB")
		}
		identity := entry.Value
		if p.KeyType == "hash" {
			identity = entry.Field
		}
		if p.KeyType != "list" && seen[identity] {
			return nil, fmt.Errorf("集合中存在重复字段或成员")
		}
		seen[identity] = true
		switch p.KeyType {
		case "hash":
			if entry.Score != "" {
				return nil, fmt.Errorf("hash 不接受 score")
			}
			data = append(data, entry.Field, entry.Value)
		case "list", "set":
			if entry.Field != "" || entry.Score != "" {
				return nil, fmt.Errorf("list/set 只接受 value")
			}
			data = append(data, entry.Value)
		case "zset":
			if entry.Field != "" || entry.Score == "" {
				return nil, fmt.Errorf("zset 需填写成员 value 与 score")
			}
			score, err := redisScore(entry.Score)
			if err != nil {
				return nil, err
			}
			data = append(data, entry.Value, score)
		}
	}
	return data, nil
}

func redisScore(value string) (string, error) {
	switch strings.ToLower(value) {
	case "inf", "+inf":
		return "+inf", nil
	case "-inf":
		return "-inf", nil
	}
	number, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
		return "", fmt.Errorf("有序集合分数必须是有效数字或 ±inf")
	}
	return strconv.FormatFloat(number, 'g', -1, 64), nil
}
