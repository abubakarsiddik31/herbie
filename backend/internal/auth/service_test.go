package auth_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/golang-jwt/jwt/v5"
)

func newTestService() *auth.Service {
	return authtest.NewService("0123456789abcdef0123456789abcdef")
}

func TestRegisterLoginFlow(t *testing.T) {
	ctx := context.Background()
	svc := newTestService()
	res, err := svc.Register(ctx, "a@b.co", "longenough1")
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if res.AccessToken == "" || res.RefreshToken == "" {
		t.Fatal("expected both tokens")
	}
	if _, err := svc.Register(ctx, "a@b.co", "longenough1"); !errors.Is(err, auth.ErrEmailTaken) {
		t.Fatalf("expected ErrEmailTaken, got %v", err)
	}
	if _, err := svc.Login(ctx, "a@b.co", "wrong"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
	if _, err := svc.Login(ctx, "a@b.co", "longenough1"); err != nil {
		t.Fatalf("Login: %v", err)
	}
}

func TestRefreshRotationAndReuseDetection(t *testing.T) {
	ctx := context.Background()
	svc := newTestService()
	reg, err := svc.Register(ctx, "a@b.co", "longenough1")
	if err != nil {
		t.Fatal(err)
	}

	second, err := svc.Refresh(ctx, reg.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	// Presenting the rotated-out token again is reuse: the whole family dies.
	if _, err := svc.Refresh(ctx, reg.RefreshToken); !errors.Is(err, auth.ErrInvalidRefresh) {
		t.Fatalf("expected ErrInvalidRefresh on reuse, got %v", err)
	}
	if _, err := svc.Refresh(ctx, second.RefreshToken); !errors.Is(err, auth.ErrInvalidRefresh) {
		t.Fatalf("family should be revoked after reuse, got %v", err)
	}
}

type failRotateStore struct {
	*authtest.FakeRefreshStore
}

func (s *failRotateStore) Rotate(_ context.Context, _, _ string, _ time.Time, _ auth.SessionMeta) error {
	return auth.ErrInvalidRefresh
}

func TestRefreshRotationConflictRevokesFamily(t *testing.T) {
	ctx := context.Background()
	users := authtest.NewFakeUsers()
	fakeRefresh := authtest.NewFakeRefreshStore()
	store := &failRotateStore{FakeRefreshStore: fakeRefresh}
	svc, err := auth.NewService(users, store, authtest.NewFakeOAuthStore(users), "0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}

	reg, err := svc.Register(ctx, "race@b.co", "longenough1")
	if err != nil {
		t.Fatal(err)
	}

	// Rotate returning ErrInvalidRefresh represents concurrent rotation
	if _, err := svc.Refresh(ctx, reg.RefreshToken); !errors.Is(err, auth.ErrInvalidRefresh) {
		t.Fatalf("expected ErrInvalidRefresh on rotate conflict, got %v", err)
	}
	// Verify family was revoked
	rec, err := fakeRefresh.Get(ctx, auth.HashRefreshToken(reg.RefreshToken))
	if err != nil || !rec.Revoked {
		t.Fatalf("family should have been revoked on conflict: %+v %v", rec, err)
	}
}

func TestWeakPasswordRejected(t *testing.T) {
	svc := newTestService()
	if _, err := svc.Register(context.Background(), "a@b.co", "short"); !errors.Is(err, auth.ErrWeakPassword) {
		t.Fatalf("expected ErrWeakPassword, got %v", err)
	}
}

// TestWrongAlgTokenRejected is the Task 5 review follow-up: prove an
// alg=none forgery is rejected at the TokenMaker.Verify primitive level.
func TestWrongAlgTokenRejected(t *testing.T) {
	tm, err := auth.NewTokenMaker("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	forged := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{"sub": "u-1"})
	signed, err := forged.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tm.Verify(signed); err == nil {
		t.Fatal("alg=none forgery must be rejected")
	}
}

func TestOAuthLoginProvisionLinkAndRelogin(t *testing.T) {
	ctx := context.Background()
	svc := newTestService()

	first, err := svc.OAuthLogin(ctx, "google", "sub-1", "o@x.co")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if first.User.Email != "o@x.co" || first.AccessToken == "" {
		t.Fatalf("bad provision result: %+v", first.User)
	}
	if _, err := svc.Login(ctx, "o@x.co", "anything"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("password login on oauth-only account should fail, got %v", err)
	}

	second, err := svc.OAuthLogin(ctx, "google", "sub-1", "o@x.co")
	if err != nil {
		t.Fatalf("relogin: %v", err)
	}
	if second.User.ID != first.User.ID {
		t.Fatal("relogin resolved a different user")
	}

	if _, err := svc.Register(ctx, "p@x.co", "longenough1"); err != nil {
		t.Fatalf("register: %v", err)
	}
	linked, err := svc.OAuthLogin(ctx, "github", "gh-9", "p@x.co")
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if _, err := svc.Login(ctx, "p@x.co", "longenough1"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("squatter password must not survive linking, got %v (user %s)", err, linked.User.ID)
	}
}

func TestOAuthLinkOntoUnverifiedAccountEvictsSquatter(t *testing.T) {
	ctx := context.Background()
	svc, refresh := newSessionService()

	squat, err := svc.Register(ctx, "victim@x.co", "attackerpass1")
	if err != nil {
		t.Fatal(err)
	}
	if live, _ := svc.Sessions(ctx, squat.User.ID); len(live) != 1 {
		t.Fatalf("setup: expected attacker session, got %d", len(live))
	}
	res, err := svc.OAuthLogin(ctx, "google", "victim-sub", "victim@x.co")
	if err != nil {
		t.Fatal(err)
	}
	if res.User.ID != squat.User.ID {
		t.Fatal("expected link onto existing account")
	}
	if _, err := svc.Login(ctx, "victim@x.co", "attackerpass1"); err == nil {
		t.Fatal("attacker password still works after OAuth link")
	}
	if ok, _ := refresh.SessionLive(ctx, squat.User.ID, squat.SessionID); ok {
		t.Fatal("attacker session still live")
	}
}

func TestOAuthCodeSingleUse(t *testing.T) {
	ctx := context.Background()
	svc := newTestService()
	res, err := svc.OAuthLogin(ctx, "google", "sub-7", "c@x.co")
	if err != nil {
		t.Fatal(err)
	}
	code, err := svc.IssueOAuthCode(ctx, res.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConsumeOAuthCode(ctx, code); err != nil {
		t.Fatalf("consume: %v", err)
	}
	if _, err := svc.ConsumeOAuthCode(ctx, code); !errors.Is(err, auth.ErrInvalidOAuthCode) {
		t.Fatalf("expected single use, got %v", err)
	}
	if _, err := svc.ConsumeOAuthCode(ctx, "bogus"); !errors.Is(err, auth.ErrInvalidOAuthCode) {
		t.Fatalf("expected ErrInvalidOAuthCode, got %v", err)
	}
}

func TestEmailValidationAndNormalization(t *testing.T) {
	ctx := context.Background()
	svc := newTestService()

	// Invalid emails
	for _, bad := range []string{"", "plainaddress", "#@%^%#$@#$@#.com", "@example.com", "Joe Smith <email@example.com>"} {
		if _, err := svc.Register(ctx, bad, "longenough1"); !errors.Is(err, auth.ErrInvalidEmail) {
			t.Errorf("expected ErrInvalidEmail for %q, got %v", bad, err)
		}
	}

	// Whitespace and case normalization
	res, err := svc.Register(ctx, "  User@Domain.COM  ", "longenough1")
	if err != nil {
		t.Fatalf("Register normalized email: %v", err)
	}
	if res.User.Email != "user@domain.com" {
		t.Fatalf("expected normalized email user@domain.com, got %q", res.User.Email)
	}

	// Login with different case and spacing
	loginRes, err := svc.Login(ctx, "USER@DOMAIN.com ", "longenough1")
	if err != nil {
		t.Fatalf("Login with case/space variance: %v", err)
	}
	if loginRes.User.ID != res.User.ID {
		t.Fatalf("user ID mismatch")
	}
}

func TestFirstUserAdminAndRBAC(t *testing.T) {
	ctx := context.Background()
	svc := newTestService()

	// First registered user becomes admin
	first, err := svc.Register(ctx, "admin@test.dev", "longenough1")
	if err != nil {
		t.Fatalf("first user: %v", err)
	}
	if first.User.Role != "admin" {
		t.Fatalf("first user should be admin, got %q", first.User.Role)
	}

	// Second registered user is regular user
	second, err := svc.Register(ctx, "regular@test.dev", "longenough1")
	if err != nil {
		t.Fatalf("second user: %v", err)
	}
	if second.User.Role != "user" {
		t.Fatalf("second user should be user, got %q", second.User.Role)
	}

	// Configured admin emails
	svc.SetAdminEmails([]string{"vip@test.dev"})
	vip, err := svc.Register(ctx, "vip@test.dev", "longenough1")
	if err != nil {
		t.Fatalf("vip user: %v", err)
	}
	if vip.User.Role != "admin" {
		t.Fatalf("vip user should be admin, got %q", vip.User.Role)
	}
}

func newSessionService() (*auth.Service, *authtest.FakeRefreshStore) {
	users := authtest.NewFakeUsers()
	refresh := authtest.NewFakeRefreshStore()
	tokens := authtest.NewFakeAuthTokens(users)
	tokens.BindRefresh(refresh)
	return authtest.NewServiceWithStores("0123456789abcdef0123456789abcdef", users, refresh, tokens), refresh
}

func TestSessionsAreIsolatedAndLogoutIsCurrentOnly(t *testing.T) {
	ctx := context.Background()
	svc, _ := newSessionService()

	a, err := svc.Register(ctx, "iso@b.co", "longenough1", auth.SessionMeta{UserAgent: "A", IP: "1.1.1.1"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.Login(ctx, "iso@b.co", "longenough1", auth.SessionMeta{UserAgent: "B", IP: "2.2.2.2"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := svc.Login(ctx, "iso@b.co", "longenough1", auth.SessionMeta{UserAgent: "C", IP: "3.3.3.3"})
	if err != nil {
		t.Fatal(err)
	}
	if a.SessionID == b.SessionID {
		t.Fatal("each login must get its own session")
	}
	a2, err := svc.Refresh(ctx, a.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if a2.SessionID != a.SessionID {
		t.Fatal("refresh must keep the session")
	}

	// Reuse of a rotated token kills only that session.
	if _, err := svc.Refresh(ctx, a.RefreshToken); !errors.Is(err, auth.ErrInvalidRefresh) {
		t.Fatalf("reuse = %v", err)
	}
	if _, err := svc.Refresh(ctx, a2.RefreshToken); !errors.Is(err, auth.ErrInvalidRefresh) {
		t.Fatal("session A should be dead")
	}
	b2, err := svc.Refresh(ctx, b.RefreshToken, auth.SessionMeta{UserAgent: "B", IP: "2.2.2.2"})
	if err != nil {
		t.Fatalf("session B must survive A's reuse: %v", err)
	}

	sessions, err := svc.Sessions(ctx, a.User.ID)
	if err != nil || len(sessions) != 2 {
		t.Fatalf("sessions = %+v err=%v", sessions, err)
	}
	byID := map[string]auth.Session{}
	for _, sess := range sessions {
		byID[sess.ID] = sess
	}
	if byID[b.SessionID].UserAgent != "B" || byID[b.SessionID].IP != "2.2.2.2" {
		t.Fatalf("session metadata: %+v", byID[b.SessionID])
	}

	if err := svc.Logout(ctx, b2.RefreshToken); err != nil {
		t.Fatal(err)
	}
	sessions, _ = svc.Sessions(ctx, a.User.ID)
	if len(sessions) != 1 || sessions[0].ID != c.SessionID {
		t.Fatalf("logout should clear only the current session, left %+v", sessions)
	}
}

func TestPasswordResetSpendsTokenAndRevokesSessions(t *testing.T) {
	ctx := context.Background()
	svc, _ := newSessionService()
	reg, err := svc.Register(ctx, "reset@b.co", "longenough1")
	if err != nil {
		t.Fatal(err)
	}

	token, to, err := svc.IssuePasswordReset(ctx, "reset@b.co")
	if err != nil || token == "" || to != "reset@b.co" {
		t.Fatalf("issue reset = %q %q %v", token, to, err)
	}
	// Issuing again supersedes the first link.
	second, _, err := svc.IssuePasswordReset(ctx, "reset@b.co")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ResetPassword(ctx, token, "evenlonger12"); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("superseded token = %v", err)
	}
	if _, err := svc.ResetPassword(ctx, second, "short"); !errors.Is(err, auth.ErrWeakPassword) {
		t.Fatalf("weak password = %v", err)
	}
	if _, err := svc.ResetPassword(ctx, second, "evenlonger12"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ResetPassword(ctx, second, "evenlonger12"); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("reuse = %v", err)
	}
	if _, err := svc.Login(ctx, "reset@b.co", "longenough1"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("old password = %v", err)
	}
	if _, err := svc.Login(ctx, "reset@b.co", "evenlonger12"); err != nil {
		t.Fatalf("new password = %v", err)
	}
	if _, err := svc.Refresh(ctx, reg.RefreshToken); !errors.Is(err, auth.ErrInvalidRefresh) {
		t.Fatal("reset must revoke existing sessions")
	}
}

func TestEmailVerificationGate(t *testing.T) {
	ctx := context.Background()
	svc, _ := newSessionService()
	svc.SetEmailVerificationRequired(true)

	reg, err := svc.Register(ctx, "verify@b.co", "longenough1")
	if err != nil {
		t.Fatal(err)
	}
	if !reg.VerificationRequired || reg.AccessToken != "" || reg.RefreshToken != "" || reg.VerificationToken == "" {
		t.Fatalf("register result: %+v", reg)
	}
	if _, err := svc.Login(ctx, "verify@b.co", "longenough1"); !errors.Is(err, auth.ErrEmailUnverified) {
		t.Fatalf("unverified login = %v", err)
	}
	if err := svc.VerifyEmail(ctx, reg.VerificationToken); err != nil {
		t.Fatal(err)
	}
	if err := svc.VerifyEmail(ctx, reg.VerificationToken); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("reuse = %v", err)
	}
	if _, err := svc.Login(ctx, "verify@b.co", "longenough1"); err != nil {
		t.Fatalf("verified login = %v", err)
	}

	if token, _, err := svc.IssueEmailVerification(ctx, "nobody@b.co"); err != nil || token != "" {
		t.Fatalf("unknown email must be silent: %q %v", token, err)
	}
}

func TestOAuthEmailsCountAsVerified(t *testing.T) {
	ctx := context.Background()
	svc, _ := newSessionService()
	svc.SetEmailVerificationRequired(true)
	res, err := svc.OAuthLogin(ctx, "google", "sub-1", "oauth@b.co")
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.Login(ctx, "oauth@b.co", "anything")
	if err == nil {
		t.Fatalf("passwordless account should reject password login: %+v", user)
	}
	// The account itself is verified, so a reset can establish a password.
	token, _, err := svc.IssuePasswordReset(ctx, "oauth@b.co")
	if err != nil || token == "" {
		t.Fatalf("reset for oauth account: %q %v", token, err)
	}
	if _, err := svc.ResetPassword(ctx, token, "longenough1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Login(ctx, "oauth@b.co", "longenough1"); err != nil {
		t.Fatalf("login after reset: %v", err)
	}
	_ = res
}
