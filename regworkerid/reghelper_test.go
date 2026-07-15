package regworkerid

import (
	"crypto/tls"
	"sync"
	"testing"
	"time"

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

func TestRegisterOne_ConflictDoesNotPolluteGlobals(t *testing.T) {
	resetRedisGlobals(t)
	_RedisConnString = "127.0.0.1:6379"

	got := RegisterOne(RegisterConf{
		Address:         "10.0.0.1:6379",
		MasterName:      "mymaster",
		ClusterMode:     true,
		MinWorkerId:     0,
		MaxWorkerId:     63,
		LifeTimeSeconds: 15,
	})
	if got != -3 {
		t.Fatalf("expected -3 for conflicting config, got %d", got)
	}
	if _RedisConnString != "127.0.0.1:6379" || _RedisClusterMode || _RedisMasterName != "" {
		t.Fatalf("conflicting config polluted globals: conn=%q cluster=%v master=%q",
			_RedisConnString, _RedisClusterMode, _RedisMasterName)
	}
}

func TestRegisterMany_ConflictDoesNotPolluteGlobals(t *testing.T) {
	resetRedisGlobals(t)
	_RedisConnString = "127.0.0.1:6379"

	got := RegisterMany(RegisterConf{
		Address:         "10.0.0.1:6379",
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
	if _RedisConnString != "127.0.0.1:6379" || _RedisClusterMode || _RedisMasterName != "" {
		t.Fatalf("conflicting config polluted globals: conn=%q cluster=%v master=%q",
			_RedisConnString, _RedisClusterMode, _RedisMasterName)
	}
}

func TestExtendLifeTimeReleasesLockOnExit(t *testing.T) {
	resetRedisGlobals(t)
	_workerIdLock = sync.Mutex{}
	_WorkerIdLifeTimeSeconds = 3
	_lifeIndex = 5
	t.Cleanup(func() { _lifeIndex = -1 })

	done := make(chan struct{})
	go func() {
		extendLifeTime(4) // stale lifeIndex: must exit on first iteration
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("extendLifeTime did not exit on stale lifeIndex")
	}

	acquired := make(chan struct{})
	go func() {
		_workerIdLock.Lock()
		_workerIdLock.Unlock()
		close(acquired)
	}()
	select {
	case <-acquired:
	case <-time.After(1 * time.Second):
		t.Fatal("_workerIdLock still held after extendLifeTime exited")
	}
}
