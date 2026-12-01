// Package databasecredential defines deployment-owned database credentials.
// Runtime consumes the provider without knowing which hosting platform issues
// the credential.
package databasecredential

import "context"

// PasswordProvider returns a password immediately before Runtime opens a new
// physical database connection. Implementations may return short-lived
// credentials such as an AWS RDS IAM authentication token.
type PasswordProvider interface {
	Password(context.Context) (string, error)
}

// PasswordProviderFunc adapts a function to PasswordProvider.
type PasswordProviderFunc func(context.Context) (string, error)

func (provider PasswordProviderFunc) Password(ctx context.Context) (string, error) {
	return provider(ctx)
}
