package auth

type UserAuthState struct {
	ID                 int64
	RoleID             int
	Status             int
	PasswordChangedAt  int64
	MustChangePassword bool
}

// Claims are looked up from a live server-side session for each request.
type Claims struct {
	SessionHash       string
	Sub               string
	Exp               int64
	User              string
	RoleID            int
	CredentialVersion *int64
}

func (c Claims) MatchesCredentialVersion(version int64) bool {
	return c.CredentialVersion != nil && *c.CredentialVersion == version
}
