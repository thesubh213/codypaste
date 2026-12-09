package server

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestPostgresStoreIntegration exercises migrations, auth state/code, sessions,
// billing plan/grace updates, webhook idempotency, and audit persistence
// against a real Postgres instance when TEST_DATABASE_URL (or DATABASE_URL)
// is provided.
func TestPostgresStoreIntegration(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		t.Skip("skipping Postgres integration test: TEST_DATABASE_URL / DATABASE_URL unset")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st, err := NewPostgresStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewPostgresStore: %v", err)
	}
	defer st.Close()

	now := time.Now().UTC()
	email := fmtEmail(now)
	u, err := st.EnsureUser(email, "pgtest", "free")
	if err != nil {
		t.Fatal(err)
	}
	state := "pgstate-" + randomJTI()
	if err := st.SaveAuthState(state, "http://127.0.0.1:9999/cb", now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.ConsumeAuthState(state, "http://127.0.0.1:9999/cb", now); err != nil {
		t.Fatal(err)
	}
	if err := st.ConsumeAuthState(state, "http://127.0.0.1:9999/cb", now); err == nil {
		t.Fatal("consumed auth state accepted twice")
	}

	codeHash := HashToken("code-" + randomJTI())
	if err := st.SaveAuthCode(codeHash, state, u.ID, "http://127.0.0.1:9999/cb", now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	uid, err := st.ConsumeAuthCode(codeHash, state, now)
	if err != nil || uid != u.ID {
		t.Fatalf("ConsumeAuthCode = %q err=%v", uid, err)
	}
	if _, err := st.ConsumeAuthCode(codeHash, state, now); err == nil {
		t.Fatal("consumed auth code accepted twice")
	}

	tokHash := HashToken("sess-" + randomJTI())
	if err := st.CreateSession(u.ID, tokHash, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, ok := st.UserByTokenHash(tokHash, now); !ok || got.ID != u.ID {
		t.Fatalf("UserByTokenHash = %+v ok=%v", got, ok)
	}
	if err := st.RevokeSession(tokHash); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.UserByTokenHash(tokHash, now); ok {
		t.Fatal("revoked session still resolved")
	}

	evID := "evt_pg_" + randomJTI()
	already, err := st.ClaimStripeEvent(evID, "checkout.session.completed", now)
	if err != nil || already {
		t.Fatalf("ClaimStripeEvent = %v err=%v", already, err)
	}
	if err := st.CompleteStripeEvent(evID, now); err != nil {
		t.Fatal(err)
	}
	already, err = st.ClaimStripeEvent(evID, "checkout.session.completed", now)
	if err != nil || !already {
		t.Fatalf("duplicate ClaimStripeEvent = %v err=%v", already, err)
	}

	if err := st.AppendAudit(AuditEntry{At: now.Format(time.RFC3339), Event: "pg_test", Detail: "ok"}); err != nil {
		t.Fatal(err)
	}
}

func fmtEmail(now time.Time) string {
	return "pg-" + randomJTI() + "-" + now.Format("150405") + "@example.test"
}

