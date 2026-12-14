// Package cognito signs in to an Amazon Cognito user pool with SRP, the flow the Amplify and Cognito JavaScript libraries use.
package cognito

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	nHex = "FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD129024E088A67CC74020BBEA63B139B22514A08798E3404DD" +
		"EF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7ED" +
		"EE386BFB5A899FA5AE9F24117C4B1FE649286651ECE45B3DC2007CB8A163BF0598DA48361C55D39A69163FA8FD24CF5F" +
		"83655D23DCA3AD961C62F356208552BB9ED529077096966D670C354E4ABC9804F1746C08CA18217C32905E462E36CE3B" +
		"E39E772C180E86039B2783A2EC07A28FB5C55DF06F4C52C9DE2BCBF6955817183995497CEA956AE515D2261898FA0510" +
		"15728E5A8AAAC42DAD33170D04507A33A85521ABDF1CBA64ECFB850458DBEF0A8AEA71575D060C7DB3970F85A6E1E4C7" +
		"ABF5AE8CDB0933D71E8C94E04A25619DCEE3D2261AD2EE6BF12FFA06D98A0864D87602733EC86A64521F2B18177B200C" +
		"BBE117577A615D6C770988C0BAD946E208E24FA074E5AB3143DB5BFCE0FD108E4B82D120A93AD2CAFFFFFFFFFFFFFFFF"
	stampLayout  = "Mon Jan 2 15:04:05 UTC 2006"
	maxBody      = 1 << 20
	httpTimeout  = 20 * time.Second
	verifier     = "PASSWORD_VERIFIER"
	derivedLabel = "Caldera Derived Key\x01"
)

var (
	bigN, _  = new(big.Int).SetString(nHex, 16)
	bigG     = big.NewInt(2)
	bigK     = hexHash(padHex(bigN) + padHex(bigG))
	poolIDRe = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-\d+_[0-9A-Za-z]+$`)
)

// Client signs in to one app client of one user pool; the app client must have no secret.
type Client struct {
	poolName string
	clientID string
	endpoint string
	http     *http.Client
	now      func() time.Time
	random   io.Reader
}

// New returns a client for a user pool, such as "eu-central-1_AbCdEf123", and one of its app clients.
func New(poolID, clientID string) (*Client, error) {
	if !poolIDRe.MatchString(poolID) || strings.TrimSpace(clientID) == "" {
		return nil, fmt.Errorf("cognito: %q is not a user pool id, or the app client id is empty", poolID)
	}
	region, name, _ := strings.Cut(poolID, "_")
	return &Client{
		poolName: name,
		clientID: clientID,
		endpoint: "https://cognito-idp." + region + ".amazonaws.com/",
		http:     &http.Client{Timeout: httpTimeout},
		now:      time.Now,
		random:   rand.Reader,
	}, nil
}

// ClientID is the app client the tokens are issued to.
func (c *Client) ClientID() string { return c.clientID }

// Tokens are what a sign-in returns, without the refresh token.
type Tokens struct {
	IDToken     string
	AccessToken string
	// Username is the user's name inside the pool, which an Amplify app keys its stored tokens by.
	Username string
	Expires  time.Time
}

// SignIn signs a user in with their password; a pool that asks for anything more, such as an MFA code, fails it.
func (c *Client) SignIn(ctx context.Context, username, password string) (Tokens, error) {
	a, bigA, err := c.newA()
	if err != nil {
		return Tokens{}, err
	}
	var challenge struct {
		ChallengeName       string
		ChallengeParameters map[string]string
		Session             string
	}
	if err := c.call(ctx, "InitiateAuth", map[string]any{
		"AuthFlow": "USER_SRP_AUTH", "ClientId": c.clientID,
		"AuthParameters": map[string]string{"USERNAME": username, "SRP_A": bigA.Text(16)},
	}, &challenge); err != nil {
		return Tokens{}, err
	}
	if challenge.ChallengeName != verifier {
		return Tokens{}, fmt.Errorf("cognito: the pool answered the sign-in with %q, not %s", challenge.ChallengeName, verifier)
	}
	p := challenge.ChallengeParameters
	user, block := p["USER_ID_FOR_SRP"], p["SECRET_BLOCK"]
	bigB, okB := new(big.Int).SetString(p["SRP_B"], 16)
	salt, okS := new(big.Int).SetString(p["SALT"], 16)
	if user == "" || block == "" || !okB || !okS {
		return Tokens{}, errors.New("cognito: the password challenge is incomplete")
	}
	key, err := passwordKey(c.poolName, user, password, a, bigA, bigB, salt)
	if err != nil {
		return Tokens{}, err
	}
	stamp := c.now().UTC().Format(stampLayout)
	sig, err := signature(key, c.poolName, user, block, stamp)
	if err != nil {
		return Tokens{}, err
	}
	var result struct {
		ChallengeName        string
		AuthenticationResult *struct{ AccessToken, IdToken string }
	}
	respond := map[string]any{
		"ChallengeName": verifier, "ClientId": c.clientID,
		"ChallengeResponses": map[string]string{
			"USERNAME": user, "PASSWORD_CLAIM_SECRET_BLOCK": block, "TIMESTAMP": stamp, "PASSWORD_CLAIM_SIGNATURE": sig,
		},
	}
	// A pool can issue the password challenge without a session, and it refuses an empty one.
	if challenge.Session != "" {
		respond["Session"] = challenge.Session
	}
	if err := c.call(ctx, "RespondToAuthChallenge", respond, &result); err != nil {
		return Tokens{}, err
	}
	if result.AuthenticationResult == nil {
		return Tokens{}, fmt.Errorf("cognito: the pool asked for %q, which an unattended sign-in cannot answer", result.ChallengeName)
	}
	t := Tokens{IDToken: result.AuthenticationResult.IdToken, AccessToken: result.AuthenticationResult.AccessToken, Username: user}
	for _, jwt := range []string{t.IDToken, t.AccessToken} {
		exp, err := expiry(jwt)
		if err != nil {
			return Tokens{}, err
		}
		if t.Expires.IsZero() || exp.Before(t.Expires) {
			t.Expires = exp
		}
	}
	return t, nil
}

// UserData returns the pool's GetUser answer for an access token, as the Cognito library caches it.
func (c *Client) UserData(ctx context.Context, accessToken string) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := c.call(ctx, "GetUser", map[string]string{"AccessToken": accessToken}, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func (c *Client) call(ctx context.Context, op string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", "AWSCognitoIdentityProviderService."+op)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("cognito %s: %w", op, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("cognito %s: %w", op, err)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Type    string `json:"__type"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		_, kind, _ := strings.Cut(e.Type, "#")
		if kind == "" {
			kind = e.Type
		}
		return fmt.Errorf("cognito %s: HTTP %d %s: %s", op, resp.StatusCode, kind, e.Message)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("cognito %s: %w", op, err)
	}
	return nil
}

func (c *Client) newA() (a, bigA *big.Int, err error) {
	buf := make([]byte, 128)
	for {
		if _, err := io.ReadFull(c.random, buf); err != nil {
			return nil, nil, err
		}
		a = new(big.Int).SetBytes(buf)
		bigA = new(big.Int).Exp(bigG, a, bigN)
		if bigA.Sign() != 0 {
			return a, bigA, nil
		}
	}
}

// passwordKey derives the key that signs the password claim, as AuthenticationHelper.getPasswordAuthenticationKey does.
func passwordKey(poolName, user, password string, a, bigA, bigB, salt *big.Int) ([]byte, error) {
	if new(big.Int).Mod(bigB, bigN).Sign() == 0 {
		return nil, errors.New("cognito: the server's SRP value is zero")
	}
	u := hexHash(padHex(bigA) + padHex(bigB))
	if u.Sign() == 0 {
		return nil, errors.New("cognito: the SRP scrambler is zero")
	}
	userHash := sha256.Sum256([]byte(poolName + user + ":" + password))
	x := hexHash(padHex(salt) + hex.EncodeToString(userHash[:]))
	base := new(big.Int).Sub(bigB, new(big.Int).Mul(bigK, new(big.Int).Exp(bigG, x, bigN)))
	base.Mod(base, bigN)
	s := new(big.Int).Exp(base, new(big.Int).Add(a, new(big.Int).Mul(u, x)), bigN)
	ikm, _ := hex.DecodeString(padHex(s))
	saltBytes, _ := hex.DecodeString(padHex(u))
	prk := hmacSum(saltBytes, ikm)
	return hmacSum(prk, []byte(derivedLabel))[:16], nil
}

func signature(key []byte, poolName, user, block, stamp string) (string, error) {
	secret, err := base64.StdEncoding.DecodeString(block)
	if err != nil {
		return "", fmt.Errorf("cognito: the secret block is not base64: %w", err)
	}
	msg := append(append([]byte(poolName+user), secret...), stamp...)
	return base64.StdEncoding.EncodeToString(hmacSum(key, msg)), nil
}

func hmacSum(key, msg []byte) []byte {
	m := hmac.New(sha256.New, key)
	_, _ = m.Write(msg)
	return m.Sum(nil)
}

// padHex is the library's padding: even length, and a leading 00 when the first bit is set.
func padHex(n *big.Int) string {
	h := n.Text(16)
	if len(h)%2 == 1 {
		h = "0" + h
	}
	if strings.ContainsAny(h[:1], "89abcdef") {
		h = "00" + h
	}
	return h
}

func hexHash(hexStr string) *big.Int {
	b, _ := hex.DecodeString(hexStr)
	sum := sha256.Sum256(b)
	return new(big.Int).SetBytes(sum[:])
}

func expiry(jwt string) (time.Time, error) {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return time.Time{}, errors.New("cognito: a token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, fmt.Errorf("cognito: a token's claims: %w", err)
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp == 0 {
		return time.Time{}, errors.New("cognito: a token has no expiry")
	}
	return time.Unix(claims.Exp, 0), nil
}
