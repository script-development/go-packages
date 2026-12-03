// Package oauthclient signs users in through an OAuth 2.0 server with the authorization-code flow,
// at Laravel Passport's endpoints: AuthorizeURL is the server's /oauth/authorize, Exchange trades the
// code for tokens at /oauth/token, and FetchUser reads the user's id, name and email from /api/user.
// StillGrants asks /api/user on each request whether an access token still stands.
package oauthclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// maxAnswer bounds every read of the server's answers, which are untrusted.
const maxAnswer = 64 << 10

// maxRedirects is Guzzle's default, which Laravel's HTTP client follows.
const maxRedirects = 5

type Options struct {
	URL          string
	ClientID     string
	ClientSecret string
	RedirectURI  string
	Logger       *slog.Logger
	// SignInTimeout and CheckTimeout are 10 s and 2 s unless set.
	SignInTimeout time.Duration
	CheckTimeout  time.Duration
}

type Client struct {
	url          string
	clientID     string
	clientSecret string
	redirectURI  string
	logger       *slog.Logger
	signIn       *http.Client
	user         *http.Client
	check        *http.Client
}

func New(o Options) *Client {
	signIn, check := o.SignInTimeout, o.CheckTimeout
	if signIn == 0 {
		signIn = 10 * time.Second
	}
	if check == 0 {
		check = 2 * time.Second
	}
	logger := o.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &Client{
		url:          o.URL,
		clientID:     o.ClientID,
		clientSecret: o.ClientSecret,
		redirectURI:  o.RedirectURI,
		logger:       logger,
		signIn:       &http.Client{Timeout: signIn, CheckRedirect: limitRedirects},
		user:         &http.Client{Timeout: signIn, CheckRedirect: limitRedirects, Transport: sendOnce{}},
		check:        &http.Client{Timeout: check, CheckRedirect: limitRedirects, Transport: sendOnce{}},
	}
}

// sendOnce gives each request an empty body without GetBody, which net/http's Transport never sends
// twice: a request the server read and then closed the connection on unanswered is not resent on a
// new one. Over HTTP/1.1 the request on the wire is unchanged.
type sendOnce struct{}

func (sendOnce) RoundTrip(req *http.Request) (*http.Response, error) {
	once := req.Clone(req.Context())
	once.Body = io.NopCloser(strings.NewReader(""))

	return http.DefaultTransport.RoundTrip(once)
}

// net/http itself drops Authorization when a redirect leaves the host, as Guzzle does.
func limitRedirects(_ *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return errTooManyRedirects
	}

	return nil
}

var errTooManyRedirects = errors.New("oauthclient: too many redirects")

// AuthorizeURL is where an app sends a user to sign in: the origin from the options, never the request.
func (c *Client) AuthorizeURL(state string) string {
	return c.url + "/oauth/authorize?" + url.Values{
		"client_id":     {c.clientID},
		"redirect_uri":  {c.redirectURI},
		"response_type": {"code"},
		"state":         {state},
	}.Encode()
}

type Tokens struct {
	Access  string
	Refresh string
}

// Any answer but a 2xx object carrying a string access_token is an error.
func (c *Client) Exchange(ctx context.Context, code string) (Tokens, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {c.clientID},
		"client_secret": {c.clientSecret},
		"redirect_uri":  {c.redirectURI},
		"code":          {code},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return Tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	answer, err := fetch(c.signIn, req)
	if err != nil {
		return Tokens{}, fmt.Errorf("oauthclient: exchanging the code: %w", err)
	}

	access, ok := answer["access_token"].(string)
	if !ok {
		return Tokens{}, errors.New("oauthclient: exchanging the code: no access_token")
	}
	refresh, _ := answer["refresh_token"].(string)

	return Tokens{Access: access, Refresh: refresh}, nil
}

type User struct {
	OAuthID string
	Name    string
	Email   string
}

// The id is taken as PHP's (string) cast takes it; a name or email that isn't a string fails.
func (c *Client) FetchUser(ctx context.Context, access string) (User, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+"/api/user", nil)
	if err != nil {
		return User{}, err
	}
	req.Header.Set("Authorization", "Bearer "+access)

	answer, err := fetch(c.user, req)
	if err != nil {
		return User{}, fmt.Errorf("oauthclient: fetching the user: %w", err)
	}

	user, ok := userFrom(answer)
	if !ok {
		return User{}, errors.New("oauthclient: fetching the user: no id, name or email of the right type")
	}

	return user, nil
}

func userFrom(answer map[string]any) (User, bool) {
	id, ok := phpString(answer["id"])
	_, present := answer["id"]
	name, nameOK := answer["name"].(string)
	email, emailOK := answer["email"].(string)
	if !present || !ok || !nameOK || !emailOK {
		return User{}, false
	}

	return User{OAuthID: id, Name: name, Email: email}, true
}

func fetch(client *http.Client, req *http.Request) (map[string]any, error) {
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	body, err := readAnswer(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, fmt.Errorf("the server answered %d", res.StatusCode)
	}

	answer, _, err := object(body)

	return answer, err
}

func readAnswer(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxAnswer+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxAnswer {
		return nil, errors.New("the answer is too long")
	}

	return body, nil
}

// whole is false when anything but whitespace follows the object.
func object(body []byte) (answer map[string]any, whole bool, err error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&answer); err != nil {
		return nil, false, errors.New("the answer is not a JSON object")
	}
	_, err = dec.Token()

	return answer, err == io.EOF, nil
}

// phpString is PHP's (string) cast of a decoded JSON value; an array or object can't be cast.
func phpString(v any) (string, bool) {
	switch value := v.(type) {
	case nil:
		return "", true
	case string:
		return value, true
	case bool:
		if value {
			return "1", true
		}

		return "", true
	case json.Number:
		if n, err := strconv.ParseInt(value.String(), 10, 64); err == nil {
			return strconv.FormatInt(n, 10), true
		}
		f, err := value.Float64()
		if err != nil || math.IsInf(f, 0) {
			return "", false
		}

		return phpFloat(f), true
	}

	return "", false
}

// phpFloat is PHP's float-to-string at precision 14: 7.5 is "7.5", 1e15 is "1.0E+15".
func phpFloat(f float64) string {
	s := strconv.FormatFloat(f, 'G', 14, 64)
	if mantissa, exponent, found := strings.Cut(s, "E"); found && !strings.Contains(mantissa, ".") {
		s = mantissa + ".0E" + exponent
	}

	return s
}

// StillGrants asks the server whether an access token still stands. Only a 401 or a 403 says no: a
// timeout, a refused connection or any other answer lets the user through, so an outage never signs
// everyone out.
func (c *Client) StillGrants(ctx context.Context, access string) bool {
	outcome := c.ask(ctx, access)
	c.logger.Info("revocation check", "outcome", outcome, "token", Fingerprint(access))

	return outcome != "revoked"
}

func (c *Client) ask(ctx context.Context, access string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+"/api/user", nil)
	if err != nil {
		return "open:request"
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Accept", "application/json")

	res, err := c.check.Do(req)
	if err != nil {
		var netErr interface{ Timeout() bool }
		switch {
		case errors.Is(err, errTooManyRedirects):
			return "open:redirects"
		case errors.As(err, &netErr) && netErr.Timeout(), errors.Is(err, context.DeadlineExceeded):
			return "open:timeout"
		}

		return "open:refused"
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxAnswer))
	_ = res.Body.Close()

	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return "revoked"
	}
	if res.StatusCode >= 200 && res.StatusCode <= 299 {
		return "granted"
	}

	return "open:status"
}

// Fingerprint is the first 8 hex characters of a token's SHA-256: enough to follow one token
// through the log, and nothing that signs anyone in.
func Fingerprint(token string) string {
	sum := sha256.Sum256([]byte(token))

	return hex.EncodeToString(sum[:])[:8]
}
