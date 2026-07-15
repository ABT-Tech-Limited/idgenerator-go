# 设计：RegisterConf 支持 Redis Cluster / Username(ACL) / TLS

日期：2026-07-15
状态：已确认

## 背景

`regworkerid` 包通过 Redis 注册/续期雪花算法的 WorkerId。当前 `RegisterConf` 仅支持
`Address`/`Password`/`DB`/`MasterName`，存在三个缺口：

1. **Cluster 模式**：`newRedisClient()` 使用 `redis.NewUniversalClient`，其在 go-redis v8
   中的行为是——`MasterName` 非空 → Sentinel 客户端；多地址 → ClusterClient；单地址 →
   普通客户端。因此"单地址集群入口"（AWS ElastiCache 配置端点、k8s Service、代理等）
   会被误判为单机客户端，遇到 MOVED 重定向即失败，且无法显式强制集群模式。
2. **Username(ACL)**：不支持 Redis 6+ 的 ACL 用户名认证。
3. **TLS**：不支持加密连接。

## 范围

- 三个缺口一次补齐：Cluster 显式开关、Username、TLSConfig。
- 仅改 Go API（`RegisterConf` + `newRedisClient`）；`reg.go` 的 C 导出函数不动。
- 依赖保持 `github.com/go-redis/redis/v8 v8.11.5`（已验证 `UniversalOptions` 含
  `Username`、`TLSConfig`，且 `opts.Cluster()` 可构造 `ClusterOptions`），不升级 v9。

## 设计

### 1. 配置结构（regworkerid/reghelper.go）

`RegisterConf` 新增 3 个字段，全部零值向后兼容：

```go
type RegisterConf struct {
    Address         string       // 现状不变；ClusterMode 下可传单个集群入口或多个节点（逗号分隔）
    Username        string       // 新增：ACL 用户名（Redis 6+），空 = 传统 requirepass 认证
    Password        string
    DB              int          // ClusterMode 下忽略（Redis Cluster 仅支持 DB 0）
    MasterName      string       // 哨兵模式的服务名；与 ClusterMode 互斥
    ClusterMode     bool         // 新增：true 强制使用 Cluster 客户端
    TLSConfig       *tls.Config  // 新增：nil = 不启用 TLS；透传 go-redis，支持 mTLS/自定义 CA
    MaxWorkerId     int32
    MinWorkerId     int32
    TotalCount      int32
    LifeTimeSeconds int32
}
```

新增 import：`crypto/tls`。

### 2. 客户端构造（newRedisClient）

统一先构造 `redis.UniversalOptions`（在现有字段基础上带上 `Username`/`TLSConfig`），
然后三分支：

1. `_RedisClusterMode && _RedisMasterName != ""` → 配置冲突，返回 `nil`；
2. `_RedisClusterMode` → `redis.NewClusterClient(opts.Cluster())`，单地址也强制集群客户端；
3. 否则 → 维持现有 `redis.NewUniversalClient(opts)`（多地址自动集群的既有行为不变）。

### 3. 状态与续期路径

沿用文件现有的全局变量模式，新增：

- `_RedisUsername string`
- `_RedisClusterMode bool`
- `_RedisTLSConfig *tls.Config`

在 `RegisterOne`/`RegisterMany` 中随其余字段一起从 conf 赋值。`extendWorkerIdFlag`
（每次续期新建客户端）与 `UnRegister` 均经 `newRedisClient()` 读全局量，自动继承新
配置，无需改动。

### 4. 错误处理

- 冲突配置（`ClusterMode` + `MasterName` 同时设置）在 `RegisterOne`/`RegisterMany` 入口、
  写入全局量之前直接拒绝（分别返回 `-3` / `[]int32{-1}`），避免失败的再注册调用污染全局量、
  破坏已注册进程的续期循环；`newRedisClient` 的 nil 冲突守卫保留作纵深防御（`UnRegister`
  等路径对 nil 静默退出）。（2026-07-15 终审发现后经人工批准的设计修订）
- `DB` 在集群模式下由 `opts.Cluster()` 自动丢弃，仅在字段注释中说明，不报错。

### 5. Cluster 兼容性

本包对 Redis 的全部操作（`Incr`/`Get`/`Set`/`Expire`/`Del`）均为单 key 命令，无事务、
无 Lua、无多 key 操作。`IdGen:WorkerId:*` 各 key 哈希到不同 slot 不影响正确性，
注册/续期/注销逻辑无需任何改动。

### 6. 测试（新建 regworkerid/reghelper_test.go）

go-redis 构造器不实际拨号，客户端类型选择可离线单测：

| 用例 | 配置 | 期望 |
| --- | --- | --- |
| 单机 | 单地址，无 MasterName，ClusterMode=false | `*redis.Client` |
| 多地址自动集群（保护现状） | 多地址 | `*redis.ClusterClient` |
| 哨兵 | MasterName 非空 | 非 nil 且非 `*redis.ClusterClient`（failover 客户端类型也是 `*redis.Client`，无法与单机区分，仅验证到此） |
| 强制集群（核心新能力） | ClusterMode=true + 单地址 | `*redis.ClusterClient` |
| 冲突 | ClusterMode=true + MasterName 非空 | `nil` |
| 透传 | ClusterMode=true + Username/TLSConfig | `client.Options()` 中字段一致 |

测试直接设置全局量，`t.Cleanup` 复位，避免跨用例污染。真实集群端到端验证列为可选
手动项，不进自动化。

## 不做的事

- `reg.go` C 导出函数签名不动（使用方仅以 Go 模块引用）。
- 不升级 go-redis v9。
- 不加 `SentinelUsername`/`SentinelPassword`（哨兵节点自身的 ACL，当前无需求）。
- README 未文档化这些字段，无需更新。
