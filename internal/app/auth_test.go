package app_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/logging"
)

func login(c *client, email, password string) response {
	c.t.Helper()
	return c.do("POST", "/v1/auth/login", map[string]any{"email": email, "password": password})
}

// refreshWith sends a copy of a refresh token, as a thief would.
func (s *shop) refreshWith(token string) response {
	s.t.Helper()
	thief := s.guest()
	thief.cookie = token
	return thief.do("POST", "/v1/auth/refresh", nil)
}

func TestANewAccountIsSignedIn(t *testing.T) {
	s := newShop(t)
	c := s.guest()
	session := c.do("POST", "/v1/auth/register", account("ada@example.com", "instructor")).want(201)
	equal(t, session.at("expires_in"), 900.0)
	me := c.get("/v1/me").want(200)
	equal(t, any(me.JSON), session.at("user"))
	equal(t, []any{me.at("email"), me.at("role")}, []any{"ada@example.com", "instructor"})
}

func TestTheRefreshCookieIsOutOfReachForScripts(t *testing.T) {
	s := newShop(t)
	answer := s.guest().do("POST", "/v1/auth/register", account("ada@example.com", "learner")).want(201)
	cookie := answer.Result().Cookies()[0]
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
		t.Errorf("cookie %v", cookie)
	}
	equal(t, []any{cookie.Path, cookie.MaxAge}, []any{"/v1/auth", 2592000})
}

func TestAnEmailBelongsToOneAccountInAnyCase(t *testing.T) {
	s := newShop(t)
	s.signUp("ada@example.com", "learner")
	s.guest().do("POST", "/v1/auth/register", account("ADA@example.com", "learner")).wantProblem(409, "email_taken")
	login(s.guest(), "Ada@Example.com", password).want(200)
}

func TestInvalidInputNamesTheFields(t *testing.T) {
	c := offlineClient(t)
	body := map[string]any{"email": "nobody", "password": "short", "role": "admin", "is_admin": true}
	answer := c.do("POST", "/v1/auth/register", body).wantProblem(422, "validation_failed")
	answer.wantFields("email", "invalid_format", "password", "too_short", "display_name", "required",
		"role", "not_allowed", "is_admin", "unknown_field")
}

func TestInputThatIsNotTheExpectedJSON(t *testing.T) {
	c := offlineClient(t)
	for body, code := range map[string]string{
		"":                 "invalid_json",
		"not json":         "invalid_json",
		`{} {}`:            "invalid_json",
		"{\"a\":\"\xff\"}": "invalid_json",
		"[]":               "invalid_format",
		"null":             "invalid_format",
	} {
		c.do("POST", "/v1/auth/login", []byte(body)).wantProblem(422, "validation_failed").wantFields("", code)
	}
}

func TestABodyHasALimit(t *testing.T) {
	c := offlineClient(t)
	body := map[string]any{"email": string(make([]byte, 200_000)), "password": "x"}
	c.do("POST", "/v1/auth/login", body).wantProblem(422, "validation_failed").wantFields("", "too_large")
}

func TestANulCharacterIsInvalidInput(t *testing.T) {
	c := offlineClient(t)
	body := account("ada@example.com", "learner")
	body["display_name"] = "a\x00b"
	c.do("POST", "/v1/auth/register", body).want(422).wantFields("display_name", "invalid_format")
}

func TestOddEmails(t *testing.T) {
	c := offlineClient(t)
	for _, email := range []string{"", "a@b@example.com", "Ada <ada@example.com>", "ada@localhost", "ada@example.com\n",
		`"a b"@example.com`, "é@example.com", "ada@[127.0.0.1]", "ada@example..com", " ada@example.com"} {
		login(c, email, password).want(422).wantFields("email", "invalid_format")
	}
}

func TestUnknownEmailAndWrongPasswordGiveTheSameAnswer(t *testing.T) {
	s := newShop(t)
	s.signUp("ada@example.com", "learner")
	wrong := login(s.guest(), "ada@example.com", "wrong password").wantProblem(401, "invalid_credentials")
	unknown := login(s.guest(), "eve@example.com", "wrong password")
	delete(wrong.JSON, "request_id")
	delete(unknown.JSON, "request_id")
	equal(t, wrong.JSON, unknown.JSON)
}

func TestTheSixthWrongPasswordIn15MinutesIsRefused(t *testing.T) {
	s := newShop(t)
	s.signUp("ada@example.com", "learner")
	s.signUp("bob@example.com", "learner")
	c := s.guest()
	for range 5 {
		login(c, "ada@example.com", "wrong password").want(401)
	}
	sixth := login(c, "ada@example.com", "wrong password").wantProblem(429, "rate_limited")
	if seconds, _ := strconv.Atoi(sixth.Header().Get("Retry-After")); seconds < 1 || seconds > 900 {
		t.Errorf("Retry-After %d", seconds)
	}
	login(c, "ada@example.com", password).want(429)
	login(c, "bob@example.com", password).want(200)
	s.clock.advance(15 * time.Minute)
	login(c, "ada@example.com", password).want(200)
}

func TestACorrectPasswordClearsTheCount(t *testing.T) {
	s := newShop(t)
	s.signUp("ada@example.com", "learner")
	for range 3 {
		for range 4 {
			login(s.guest(), "ada@example.com", "wrong password").want(401)
		}
		login(s.guest(), "ada@example.com", password).want(200)
	}
}

func TestParallelGuessesDoNotGetPastTheLimit(t *testing.T) {
	s := newShop(t)
	s.signUp("ada@example.com", "learner")
	statuses := parallel(12, func(n int) int {
		return login(s.guest(), "ada@example.com", fmt.Sprint("guess ", n)).Code
	})
	equal(t, statuses, map[int]int{401: 5, 429: 7})
}

func TestRegistrationsFromOneAddressAreLimited(t *testing.T) {
	s := newShop(t)
	for n := range 20 {
		s.signUp(fmt.Sprintf("user%d@example.com", n), "learner")
	}
	s.guest().do("POST", "/v1/auth/register", account("one-more@example.com", "learner")).wantProblem(429, "rate_limited")
}

func TestRefreshGivesANewSession(t *testing.T) {
	s := newShop(t)
	c := s.guest()
	session := c.do("POST", "/v1/auth/register", account("ada@example.com", "learner")).want(201)
	first := c.cookie
	refreshed := c.do("POST", "/v1/auth/refresh", nil).want(200)
	equal(t, refreshed.at("user"), session.at("user"))
	if c.cookie == first {
		t.Error("the refresh token stayed the same")
	}
	c.do("POST", "/v1/auth/refresh", nil).want(200)
}

func TestAUsedRefreshTokenRevokesItsFamily(t *testing.T) {
	s := newShop(t)
	c := s.signUp("ada@example.com", "learner")
	stolen := c.cookie
	otherDevice := s.guest()
	login(otherDevice, "ada@example.com", password).want(200)
	c.do("POST", "/v1/auth/refresh", nil).want(200)

	s.refreshWith(stolen).wantProblem(401, "unauthenticated")

	c.do("POST", "/v1/auth/refresh", nil).want(401)
	otherDevice.do("POST", "/v1/auth/refresh", nil).want(200)
}

func TestOneTokenRefreshedInParallelGivesOneSession(t *testing.T) {
	s := newShop(t)
	token := s.signUp("ada@example.com", "learner").cookie
	statuses := parallel(8, func(int) int { return s.refreshWith(token).Code })
	equal(t, statuses, map[int]int{200: 1, 401: 7})
}

func TestRefreshWithoutOrWithAnUnknownCookie(t *testing.T) {
	s := newShop(t)
	s.guest().do("POST", "/v1/auth/refresh", nil).want(401)
	s.refreshWith("unknown").want(401)
}

func TestSessionsExpire(t *testing.T) {
	s := newShop(t)
	c := s.signUp("ada@example.com", "learner")
	s.clock.advance(14 * time.Minute)
	c.get("/v1/me").want(200)
	s.clock.advance(time.Minute)
	c.get("/v1/me").wantProblem(401, "unauthenticated")
	s.clock.advance(30 * 24 * time.Hour)
	c.do("POST", "/v1/auth/refresh", nil).want(401)
}

func TestLogoutRevokesTheRefreshToken(t *testing.T) {
	s := newShop(t)
	c := s.signUp("ada@example.com", "learner")
	token := c.cookie
	answer := c.do("POST", "/v1/auth/logout", nil).want(204)
	if cookie := answer.Result().Cookies()[0]; cookie.MaxAge >= 0 || cookie.Path != "/v1/auth" {
		t.Errorf("the browser keeps the cookie: %v", cookie)
	}
	s.refreshWith(token).want(401)
	s.guest().do("POST", "/v1/auth/logout", nil).want(204)
}

func TestForeignTokensAreRefused(t *testing.T) {
	s := newShop(t)
	c := s.signUp("ada@example.com", "learner")
	claims := func(changes jwt.MapClaims) jwt.MapClaims {
		all := jwt.MapClaims{}
		if _, _, err := jwt.NewParser().ParseUnverified(c.token, all); err != nil {
			t.Fatal(err)
		}
		all["exp"] = time.Now().Add(9 * 24 * time.Hour).Unix()
		for name, value := range changes {
			all[name] = value
		}
		return all
	}
	sign := func(method jwt.SigningMethod, claims jwt.Claims, key any) string {
		token, err := jwt.NewWithClaims(method, claims).SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	// The private key is made from the secret, as in the application.
	key := func(secret string) ed25519.PrivateKey {
		seed := sha256.Sum256([]byte("access tokens of the market\n" + secret))
		return ed25519.NewKeyFromSeed(seed[:])
	}
	right := key(tokenSecret)
	guest := s.guest()
	guest.token = sign(jwt.SigningMethodEdDSA, claims(nil), right)
	guest.get("/v1/me").want(200) // the claims are right, only the changes below are wrong
	for name, token := range map[string]string{
		"other secret":   sign(jwt.SigningMethodEdDSA, claims(nil), key("another secret, also 32 bytes long")),
		"no signature":   sign(jwt.SigningMethodNone, claims(nil), jwt.UnsafeAllowNoneSignatureType),
		"the secret":     sign(jwt.SigningMethodHS256, claims(nil), []byte(tokenSecret)),
		"the public key": sign(jwt.SigningMethodHS256, claims(nil), []byte(right.Public().(ed25519.PublicKey))),
		"other issuer":   sign(jwt.SigningMethodEdDSA, claims(jwt.MapClaims{"iss": "elsewhere"}), right),
		"no user":        sign(jwt.SigningMethodEdDSA, claims(jwt.MapClaims{"sub": "ada"}), right),
		"no expiry":      sign(jwt.SigningMethodEdDSA, claims(jwt.MapClaims{"exp": nil}), right),
		"no token":       "not.a.token",
	} {
		guest.token = token
		if answer := guest.get("/v1/me"); answer.Code != 401 {
			t.Errorf("%s: got %d", name, answer.Code)
		}
	}
	guest.token = ""
	guest.get("/v1/me").want(401)
	guest.do("GET", "/v1/me", nil, "Authorization", "Bearer ").want(401)
}

func TestErrorsOfTheDatabaseDoNotLogValues(t *testing.T) {
	s := newShop(t)
	var logs bytes.Buffer
	s.start(app.Options{RegistrationsPerAddress: 20, Log: logging.New(&logs)})
	s.exec(`CREATE FUNCTION tell() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'refused %', NEW.email USING DETAIL = NEW.password_hash; END $$`)
	s.exec(`CREATE TRIGGER tell BEFORE INSERT ON users FOR EACH ROW EXECUTE FUNCTION tell()`)
	defer s.exec(`DROP FUNCTION tell CASCADE`)

	// Without the check against the contract, which has no status 500.
	body, _ := json.Marshal(account("ada@example.com", "learner"))
	answer := httptest.NewRecorder()
	s.handler.ServeHTTP(answer, httptest.NewRequest("POST", "/v1/auth/register", bytes.NewReader(body)))
	equal(t, answer.Code, 500)
	for text, want := range map[string]bool{"P0001": true, "ada@example.com": false, "argon2id": false} {
		if strings.Contains(logs.String(), text) != want {
			t.Errorf("%q in the log should be %v: %s", text, want, &logs)
		}
	}
}
