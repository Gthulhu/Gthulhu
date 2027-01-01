package service

import (
	"context"
	"fmt"

	"github.com/Gthulhu/api/config"
	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/pkg/logger"
)

// Earlier releases created the admin account with these sample values unless
// they were configured.
const (
	sampleAdminEmail    = "admin@example.com"
	sampleAdminPassword = "your-password-here"
)

func checkAdminAccount(account config.AccountConfig) error {
	if account.AdminEmail == "" {
		return fmt.Errorf("account.admin_email is required")
	}
	switch account.AdminPassword.Value() {
	case "":
		return fmt.Errorf("account.admin_password is required")
	case sampleAdminPassword:
		return fmt.Errorf("account.admin_password is the sample value; choose your own")
	}
	return nil
}

// replaceSampleAdminPassword moves an existing admin account from the sample
// password to the configured one and ends its sessions. An account with any
// other password is left alone.
func (svc *Service) replaceSampleAdminPassword(ctx context.Context, account config.AccountConfig) error {
	opts := &domain.QueryUserOptions{UserNames: []string{account.AdminEmail, sampleAdminEmail}}
	if err := svc.Repo.QueryUsers(ctx, opts); err != nil {
		return err
	}
	for _, user := range opts.Result {
		sample, err := user.Password.Cmp(sampleAdminPassword)
		if err != nil {
			return fmt.Errorf("check password of %s: %w", user.UserName, err)
		}
		if !sample {
			continue
		}
		user.Password = domain.EncryptedPassword(account.AdminPassword.Value())
		user.TokenVersion++
		user.RefreshTokens = nil
		if err := svc.Repo.UpdateUser(ctx, user); err != nil {
			return err
		}
		logger.Logger(ctx).Warn().Msgf("account %s still had the sample password; it now has the configured admin password", user.UserName)
	}
	return nil
}
