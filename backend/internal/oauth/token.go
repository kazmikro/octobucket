package oauth

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"golang.org/x/oauth2"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// storedToken is a token as rclone keeps it in its config ("token"), so a
// kind hands the secret to rclone as it is.
type storedToken struct {
	AccessToken  string    `json:"access_token"`
	TokenType    string    `json:"token_type,omitempty"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	Expiry       time.Time `json:"expiry"`
}

// TokenSecret is a token as one secret: JSON in the shape rclone reads,
// written to the keyring at once.
func TokenSecret(tok source.Token) creds.Secret {
	data, _ := json.Marshal(storedToken{
		AccessToken:  tok.AccessToken.Reveal(),
		TokenType:    "Bearer",
		RefreshToken: tok.RefreshToken.Reveal(),
		Expiry:       tok.Expiry,
	})
	return creds.NewSecret(string(data))
}

// ParseToken reads a secret written by TokenSecret (or by rclone).
func ParseToken(secret creds.Secret) (source.Token, error) {
	var st storedToken
	if err := json.Unmarshal([]byte(secret.Reveal()), &st); err != nil {
		return source.Token{}, errors.New("the stored token is not JSON")
	}
	if st.AccessToken == "" {
		return source.Token{}, errors.New("the stored token has no access token")
	}
	return source.Token{
		AccessToken:  creds.NewSecret(st.AccessToken),
		RefreshToken: creds.NewSecret(st.RefreshToken),
		Expiry:       st.Expiry,
	}, nil
}

func fromOAuth2(tok *oauth2.Token) source.Token {
	return source.Token{
		AccessToken:  creds.NewSecret(tok.AccessToken),
		RefreshToken: creds.NewSecret(tok.RefreshToken),
		Expiry:       tok.Expiry,
	}
}

func config(cfg source.SignIn, redirect string) *oauth2.Config {
	style := oauth2.AuthStyleAutoDetect
	if cfg.ClientSecret.IsEmpty() {
		// A public client: its id goes in the body, there is no secret to
		// send in a header.
		style = oauth2.AuthStyleInParams
	}
	return &oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret.Reveal(),
		Endpoint:     oauth2.Endpoint{AuthURL: cfg.AuthURL, TokenURL: cfg.TokenURL, AuthStyle: style},
		RedirectURL:  redirect,
		Scopes:       cfg.Scopes,
	}
}

// checkEndpoint refuses an endpoint a code or a token could leak from:
// https only, but for 127.0.0.1 (a fake server in tests).
func checkEndpoint(raw string) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return fmt.Errorf("endpoint %q: %w", raw, err)
	case u.Scheme == "https" && u.Host != "":
		return nil
	case u.Scheme == "http" && u.Hostname() == "127.0.0.1":
		return nil
	}
	return fmt.Errorf("endpoint %q is not https", raw)
}

func coded(kind, code, format string, args ...any) *rpc.Error {
	e := rpc.Errorf(kind, format, args...)
	e.Data.Detail = code
	return e
}

func staleError(id string) *rpc.Error {
	return coded(rpc.KindValidation, source.ProblemSignInStale, "sign-in %s is not known (any more)", id)
}

// serviceError is a refusal of the token endpoint in the service's words.
func serviceError(code string, err error) *rpc.Error {
	var re *oauth2.RetrieveError
	msg := err.Error()
	if errors.As(err, &re) && re.ErrorCode != "" {
		msg = re.ErrorCode
		if re.ErrorDescription != "" {
			msg = re.ErrorDescription
		}
	}
	return coded(rpc.KindAuth, code, "the service refused the sign-in: %s", msg).
		WithParams(map[string]any{"message": msg})
}
