package skillstest

import "github.com/google/go-containerregistry/pkg/authn"

func basic(a Auth) authn.Authenticator {
	return authn.FromConfig(authn.AuthConfig{Username: a.User, Password: a.Password})
}
