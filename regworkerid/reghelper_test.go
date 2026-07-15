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
