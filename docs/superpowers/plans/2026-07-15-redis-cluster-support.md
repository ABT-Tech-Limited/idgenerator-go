# RegisterConf 支持 Redis Cluster / Username(ACL) / TLS 实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 为 `regworkerid.RegisterConf` 增加显式 Redis Cluster 模式、ACL 用户名与 TLS 支持，且零值完全向后兼容。

**Architecture:** 在 `RegisterConf` 上新增 `Username`/`ClusterMode`/`TLSConfig` 三字段，随现有字段一起拷贝到包级全局量；`newRedisClient()` 统一构造 `redis.UniversalOptions`，`ClusterMode=true` 时用 `opts.Cluster()` 强制构造 `*redis.ClusterClient`，与 `MasterName` 冲突时返回 nil 复用现有错误分支。续期（`extendWorkerIdFlag`）与注销（`UnRegister`）路径经 `newRedisClient()` 读全局量，自动继承新配置，无需改动。

**Tech Stack:** Go 1.17，`github.com/go-redis/redis/v8 v8.11.5`（不升级、不新增依赖）。

**Spec:** `docs/superpowers/specs/2026-07-15-redis-cluster-support-design.md`

## Global Constraints

- 依赖锁定 `github.com/go-redis/redis/v8 v8.11.5`，不升级 v9，不引入新依赖；go.mod 的 `go 1.17` 不变。
- `reg.go` 的 C 导出函数（`RegisterOne`/`RegisterMany`/`UnRegister`/`Validate`）签名与内容一律不动。
- `RegisterConf` 新字段零值行为必须与现状完全一致（不传 = 旧行为）。
- 新增代码注释一律用英文；已有中文注释所在行不改动（仓库规则：代码文件不写入中文）。
- 对 Redis 的操作保持单 key 命令，不引入事务/Lua/多 key 操作。
- Commit message 用英文 conventional 格式。
- 测试不得依赖真实 Redis（go-redis 构造器不拨号，全部离线断言）。

---

### Task 1: 现状特征测试（钉住既有客户端选择行为）

**Files:**
- Create: `regworkerid/reghelper_test.go`
- 被测对象（不修改）: `regworkerid/reghelper.go:219-231`（`newRedisClient`）

**Interfaces:**
- Consumes: 包级全局量 `_RedisConnString`、`_RedisMasterName`、`_RedisPassword`、`_RedisDB`、`_MaxWorkerId`、`_MinWorkerId`、`_WorkerIdLifeTimeSeconds`（均已存在于 `reghelper.go`）；`newRedisClient() redis.UniversalClient`。
- Produces: 测试辅助函数 `resetRedisGlobals(t *testing.T)`——Task 2 会扩展它并新增用例到同一文件。

**说明：** 这些是特征测试（characterization tests），针对当前已有行为，写完应当直接通过；作用是在 Task 2 改动 `newRedisClient` 时保护三条既有路径（单机/多地址自动集群/哨兵）不被破坏。

- [ ] **Step 1: 写特征测试**

创建 `regworkerid/reghelper_test.go`，内容如下：

```go
package regworkerid

import (
	"testing"

	"github.com/go-redis/redis/v8"
)

// resetRedisGlobals restores package-level redis config globals after a test,
// so test cases never leak state into each other.
func resetRedisGlobals(t *testing.T) {
	t.Cleanup(func() {
		_RedisConnString = ""
		_RedisPassword = ""
		_RedisDB = 0
		_RedisMasterName = ""
		_MaxWorkerId = 0
		_MinWorkerId = 0
		_WorkerIdLifeTimeSeconds = 15
	})
}

func TestNewRedisClient_SingleAddr(t *testing.T) {
	resetRedisGlobals(t)
	_RedisConnString = "127.0.0.1:6379"

	client := newRedisClient()
	if client == nil {
		t.Fatal("expected client, got nil")
	}
	defer func() { _ = client.Close() }()

	if _, ok := client.(*redis.Client); !ok {
		t.Fatalf("expected *redis.Client, got %T", client)
	}
}

func TestNewRedisClient_MultiAddrAutoCluster(t *testing.T) {
	resetRedisGlobals(t)
	_RedisConnString = "127.0.0.1:6379,127.0.0.1:6380"

	client := newRedisClient()
	if client == nil {
		t.Fatal("expected client, got nil")
	}
	defer func() { _ = client.Close() }()

	if _, ok := client.(*redis.ClusterClient); !ok {
		t.Fatalf("expected *redis.ClusterClient, got %T", client)
	}
}

func TestNewRedisClient_SentinelMasterName(t *testing.T) {
	resetRedisGlobals(t)
	_RedisConnString = "127.0.0.1:26379,127.0.0.1:26380"
	_RedisMasterName = "mymaster"

	client := newRedisClient()
	if client == nil {
		t.Fatal("expected client, got nil")
	}
	defer func() { _ = client.Close() }()

	// The failover (sentinel) client shares the concrete type *redis.Client
	// with the simple client, so we can only assert it is not a cluster client.
	if _, ok := client.(*redis.ClusterClient); ok {
		t.Fatalf("expected non-cluster client, got %T", client)
	}
}
```

- [ ] **Step 2: 运行测试，确认全部通过**

Run: `go test ./regworkerid/ -v`
Expected: PASS，3 个用例全绿（这是特征测试，钉住现状，写完即应通过；若有失败说明对现状行为的理解有误，必须先停下来核实 `newRedisClient` 实际行为，不得继续 Task 2）。

- [ ] **Step 3: Commit**

```bash
git add regworkerid/reghelper_test.go
git commit -m "test: add characterization tests for redis client selection"
```

---

### Task 2: ClusterMode / Username / TLS 支持（TDD）

**Files:**
- Modify: `regworkerid/reghelper.go`（import 块 `:3-12`、全局量 `:29-32`、`RegisterConf :39-48`、`RegisterMany` 赋值块 `:115-121`、`RegisterOne` 赋值块 `:174-180`、`newRedisClient :219-231`；行号为 Task 1 完成时的位置）
- Modify: `regworkerid/reghelper_test.go`（扩展 `resetRedisGlobals`，新增 6 个用例）

**Interfaces:**
- Consumes: Task 1 的 `resetRedisGlobals(t *testing.T)`；现有全局量与 `newRedisClient()`。
- Produces（对外 API）: `RegisterConf` 新字段 `Username string`、`ClusterMode bool`、`TLSConfig *tls.Config`；新包级全局量 `_RedisUsername string`、`_RedisClusterMode bool`、`_RedisTLSConfig *tls.Config`。`newRedisClient()` 在 `ClusterMode && MasterName != ""` 时返回 `nil`。

- [ ] **Step 1: 写失败测试**

对 `regworkerid/reghelper_test.go` 做两处修改。

第一处，把 `resetRedisGlobals` 整体替换为（增加三个新全局量的复位，import 块加入 `crypto/tls`）：

```go
import (
	"crypto/tls"
	"testing"

	"github.com/go-redis/redis/v8"
)

// resetRedisGlobals restores package-level redis config globals after a test,
// so test cases never leak state into each other.
func resetRedisGlobals(t *testing.T) {
	t.Cleanup(func() {
		_RedisConnString = ""
		_RedisUsername = ""
		_RedisPassword = ""
		_RedisDB = 0
		_RedisMasterName = ""
		_RedisClusterMode = false
		_RedisTLSConfig = nil
		_MaxWorkerId = 0
		_MinWorkerId = 0
		_WorkerIdLifeTimeSeconds = 15
	})
}
```

第二处，在文件末尾追加 6 个用例：

```go
func TestNewRedisClient_ClusterModeSingleAddr(t *testing.T) {
	resetRedisGlobals(t)
	_RedisConnString = "cluster.example.com:6379"
	_RedisClusterMode = true

	client := newRedisClient()
	if client == nil {
		t.Fatal("expected client, got nil")
	}
	defer func() { _ = client.Close() }()

	if _, ok := client.(*redis.ClusterClient); !ok {
		t.Fatalf("expected *redis.ClusterClient, got %T", client)
	}
}

func TestNewRedisClient_ClusterModeConflictsWithMasterName(t *testing.T) {
	resetRedisGlobals(t)
	_RedisConnString = "127.0.0.1:6379"
	_RedisClusterMode = true
	_RedisMasterName = "mymaster"

	if client := newRedisClient(); client != nil {
		_ = client.Close()
		t.Fatalf("expected nil client for conflicting config, got %T", client)
	}
}

func TestNewRedisClient_ClusterModePassthrough(t *testing.T) {
	resetRedisGlobals(t)
	_RedisConnString = "cluster.example.com:6379"
	_RedisClusterMode = true
	_RedisUsername = "acl-user"
	_RedisPassword = "secret"
	_RedisTLSConfig = &tls.Config{ServerName: "cluster.example.com"}

	client := newRedisClient()
	cc, ok := client.(*redis.ClusterClient)
	if !ok {
		t.Fatalf("expected *redis.ClusterClient, got %T", client)
	}
	defer func() { _ = cc.Close() }()

	opts := cc.Options()
	if opts.Username != "acl-user" || opts.Password != "secret" {
		t.Fatalf("expected username/password passthrough, got %q/%q", opts.Username, opts.Password)
	}
	if opts.TLSConfig == nil || opts.TLSConfig.ServerName != "cluster.example.com" {
		t.Fatalf("expected TLS config passthrough, got %+v", opts.TLSConfig)
	}
}

func TestNewRedisClient_SimpleClientPassthrough(t *testing.T) {
	resetRedisGlobals(t)
	_RedisConnString = "127.0.0.1:6379"
	_RedisUsername = "acl-user"
	_RedisTLSConfig = &tls.Config{ServerName: "redis.example.com"}

	client := newRedisClient()
	sc, ok := client.(*redis.Client)
	if !ok {
		t.Fatalf("expected *redis.Client, got %T", client)
	}
	defer func() { _ = sc.Close() }()

	opts := sc.Options()
	if opts.Username != "acl-user" {
		t.Fatalf("expected username passthrough, got %q", opts.Username)
	}
	if opts.TLSConfig == nil || opts.TLSConfig.ServerName != "redis.example.com" {
		t.Fatalf("expected TLS config passthrough, got %+v", opts.TLSConfig)
	}
}

func TestRegisterOne_ClusterConflictReturnsError(t *testing.T) {
	resetRedisGlobals(t)

	got := RegisterOne(RegisterConf{
		Address:         "127.0.0.1:6379",
		MasterName:      "mymaster",
		ClusterMode:     true,
		MinWorkerId:     0,
		MaxWorkerId:     63,
		LifeTimeSeconds: 15,
	})
	if got != -3 {
		t.Fatalf("expected -3 for conflicting config, got %d", got)
	}
}

func TestRegisterMany_ClusterConflictReturnsError(t *testing.T) {
	resetRedisGlobals(t)

	got := RegisterMany(RegisterConf{
		Address:         "127.0.0.1:6379",
		MasterName:      "mymaster",
		ClusterMode:     true,
		MinWorkerId:     0,
		MaxWorkerId:     63,
		TotalCount:      2,
		LifeTimeSeconds: 15,
	})
	if len(got) != 1 || got[0] != -1 {
		t.Fatalf("expected [-1] for conflicting config, got %v", got)
	}
}
```

- [ ] **Step 2: 运行测试，确认编译失败（红）**

Run: `go test ./regworkerid/ -v`
Expected: FAIL — 编译错误 `undefined: _RedisUsername`、`undefined: _RedisClusterMode`、`undefined: _RedisTLSConfig`、`unknown field 'ClusterMode' in struct literal of type RegisterConf` 之类，整包 `[build failed]`。这是 Go 下 TDD 的合法"红"状态。

- [ ] **Step 3: 实现（改 `regworkerid/reghelper.go` 五处）**

第一处，import 块加入 `crypto/tls`：

```go
import (
	"context"
	"crypto/tls"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-redis/redis/v8"
)
```

第二处，全局量块（原 `:29-32`）替换为：

```go
var _RedisConnString = ""
var _RedisUsername = ""
var _RedisPassword = ""
var _RedisDB int = 0
var _RedisMasterName = ""
var _RedisClusterMode = false
var _RedisTLSConfig *tls.Config = nil
```

第三处，`RegisterConf`（原 `:39-48`）替换为（已有中文注释行原样保留，新字段用英文注释）：

```go
type RegisterConf struct {
	Address         string // 注意：哨兵模式下，这里传入的是 Sentinel 节点，不是 Redis 节点
	Username        string // Redis 6+ ACL username, leave empty for legacy requirepass auth
	Password        string
	DB              int
	MasterName      string // 注意：哨兵模式下，这里必须传入 Sentinel 服务名称
	ClusterMode     bool        // force a Redis Cluster client even with a single address; mutually exclusive with MasterName; DB is ignored in cluster mode
	TLSConfig       *tls.Config // non-nil enables TLS for the redis connection
	MaxWorkerId     int32
	MinWorkerId     int32
	TotalCount      int32 // 注意：仅对 RegisterMany 生效
	LifeTimeSeconds int32
}
```

第四处，`RegisterMany` 与 `RegisterOne` 的 conf→全局量赋值块各插入三行。`RegisterMany`（原 `:115-121`）改为：

```go
	_MaxWorkerId = conf.MaxWorkerId
	_MinWorkerId = conf.MinWorkerId
	_RedisConnString = conf.Address
	_RedisUsername = conf.Username
	_RedisPassword = conf.Password
	_RedisDB = conf.DB
	_RedisMasterName = conf.MasterName
	_RedisClusterMode = conf.ClusterMode
	_RedisTLSConfig = conf.TLSConfig
	_WorkerIdLifeTimeSeconds = conf.LifeTimeSeconds
```

`RegisterOne`（原 `:174-180`，注意此函数还有一行 `_loopCount = 0` 紧随其后，保留）改为：

```go
	_MaxWorkerId = conf.MaxWorkerId
	_MinWorkerId = conf.MinWorkerId
	_RedisConnString = conf.Address
	_RedisUsername = conf.Username
	_RedisPassword = conf.Password
	_RedisDB = conf.DB
	_RedisMasterName = conf.MasterName
	_RedisClusterMode = conf.ClusterMode
	_RedisTLSConfig = conf.TLSConfig
	_WorkerIdLifeTimeSeconds = conf.LifeTimeSeconds
	_loopCount = 0
```

第五处，`newRedisClient`（原 `:219-231`）整体替换为（原注释掉的 PoolSize 等调优参数一并删除——它们只是死注释）：

```go
func newRedisClient() redis.UniversalClient {
	// ClusterMode and MasterName (sentinel) are mutually exclusive; callers
	// treat a nil client as an invalid-config / init failure.
	if _RedisClusterMode && _RedisMasterName != "" {
		return nil
	}

	opts := &redis.UniversalOptions{
		Addrs:      strings.Split(_RedisConnString, ","),
		Username:   _RedisUsername,
		Password:   _RedisPassword,
		DB:         _RedisDB,
		MasterName: _RedisMasterName,
		TLSConfig:  _RedisTLSConfig,
	}

	if _RedisClusterMode {
		// Force a cluster client even for a single address (e.g. a managed
		// cluster endpoint). opts.Cluster() intentionally drops DB.
		return redis.NewClusterClient(opts.Cluster())
	}

	return redis.NewUniversalClient(opts)
}
```

- [ ] **Step 4: 运行全部测试，确认通过（绿）**

Run: `go test ./regworkerid/ -v`
Expected: PASS，9 个用例全绿（Task 1 的 3 个特征测试必须仍然通过——它们保护既有单机/多地址/哨兵行为不回归）。

- [ ] **Step 5: 静态检查**

Run: `go vet ./regworkerid/ && gofmt -l regworkerid/`
Expected: 无任何输出（vet 干净，gofmt 无待格式化文件）。若 `gofmt -l` 列出文件，运行 `gofmt -w regworkerid/` 后重跑 Step 4。

- [ ] **Step 6: Commit**

```bash
git add regworkerid/reghelper.go regworkerid/reghelper_test.go
git commit -m "feat: support Redis cluster mode, ACL username and TLS in RegisterConf"
```

---

## 验证清单（计划完成后）

- `go test ./regworkerid/ -v` 全绿（9 用例）。
- `go vet ./regworkerid/`、`gofmt -l regworkerid/` 无输出。
- `git diff main -- reg.go` 为空（C 导出未被触碰）。
- 零值兼容：不设新字段时 `newRedisClient` 行为与改动前逐分支一致（单地址→`*redis.Client`；多地址→`*redis.ClusterClient`；MasterName→failover）。
- 可选手动项（不阻塞）：对真实 Redis Cluster 跑一次 `RegisterOne`（`ClusterMode: true` + 单入口地址）验证注册/续期/注销。
