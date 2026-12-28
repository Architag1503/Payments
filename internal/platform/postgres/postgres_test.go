package postgres_test

import (
	"testing"

	"github.com/fiston-user/payments/internal/platform/postgres"
)

func TestDirectDSN(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "neon pooled url",
			in:   "postgres://wallet_app:secret@ep-example-123456-pooler.c-1.us-east-2.aws.neon.tech/wallet?sslmode=require&channel_binding=require",
			want: "postgres://wallet_app:secret@ep-example-123456.c-1.us-east-2.aws.neon.tech/wallet?sslmode=require&channel_binding=require",
		},
		{
			name: "neon pooled url with port",
			in:   "postgresql://wallet_app:secret@ep-cool-rain-123456-pooler.us-east-2.aws.neon.tech:5432/wallet?sslmode=require",
			want: "postgresql://wallet_app:secret@ep-cool-rain-123456.us-east-2.aws.neon.tech:5432/wallet?sslmode=require",
		},
		{
			name: "neon already direct",
			in:   "postgres://wallet_owner:secret@ep-example-123456.c-1.us-east-2.aws.neon.tech/wallet?sslmode=require",
			want: "postgres://wallet_owner:secret@ep-example-123456.c-1.us-east-2.aws.neon.tech/wallet?sslmode=require",
		},
		{
			name: "local postgres unchanged",
			in:   "postgres://wallet_app:wallet_app@localhost:5432/wallet?sslmode=disable",
			want: "postgres://wallet_app:wallet_app@localhost:5432/wallet?sslmode=disable",
		},
		{
			name: "docker service unchanged",
			in:   "postgres://wallet_app:wallet_app@postgres:5432/wallet?sslmode=disable",
			want: "postgres://wallet_app:wallet_app@postgres:5432/wallet?sslmode=disable",
		},
		{
			name: "non-neon pooler host unchanged",
			in:   "postgres://user:pass@db-pooler.example.internal:5432/wallet",
			want: "postgres://user:pass@db-pooler.example.internal:5432/wallet",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := postgres.DirectDSN(tt.in); got != tt.want {
				t.Errorf("DirectDSN(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
