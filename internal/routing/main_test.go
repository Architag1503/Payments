package routing_test

import (
	"testing"

	"github.com/fiston-user/payments/internal/platform/testkit"
)

var (
	testRedisURL    string
	testPostgresURL string
)

func TestMain(m *testing.M) {
	testkit.Main(m, func(k *testkit.Kit) {
		testPostgresURL = k.Postgres("wallet")
		testRedisURL = k.Redis()
	})
}
