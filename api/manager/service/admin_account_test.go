package service

import (
	"context"
	"testing"

	"github.com/Gthulhu/api/config"
	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/pkg/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func storedUser(t *testing.T, name, password string) *domain.User {
	t.Helper()
	hash, err := util.CreateArgon2Hash(password)
	require.NoError(t, err)
	return &domain.User{
		BaseEntity:    domain.BaseEntity{ID: bson.NewObjectID()},
		UserName:      name,
		Password:      domain.EncryptedPassword(hash),
		TokenVersion:  3,
		RefreshTokens: []domain.RefreshSession{{JTI: "session"}},
	}
}

func TestReplaceSampleAdminPassword(t *testing.T) {
	sample := storedUser(t, sampleAdminEmail, sampleAdminPassword)
	changed := storedUser(t, "ops@example.org", "already-changed")
	changedHash := changed.Password

	repo := domain.NewMockRepository(t)
	repo.EXPECT().QueryUsers(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, opts *domain.QueryUserOptions) error {
		assert.ElementsMatch(t, []string{"ops@example.org", sampleAdminEmail}, opts.UserNames)
		opts.Result = []*domain.User{sample, changed}
		return nil
	})
	repo.EXPECT().UpdateUser(mock.Anything, sample).Return(nil).Once()

	svc := &Service{Repo: repo}
	require.NoError(t, svc.replaceSampleAdminPassword(context.Background(), config.AccountConfig{AdminEmail: "ops@example.org", AdminPassword: "configured"}))

	assert.Equal(t, domain.EncryptedPassword("configured"), sample.Password)
	assert.EqualValues(t, 4, sample.TokenVersion, "existing sessions must end")
	assert.Empty(t, sample.RefreshTokens)
	assert.Equal(t, changedHash, changed.Password)
}

func TestCheckAdminAccount(t *testing.T) {
	assert.NoError(t, checkAdminAccount(config.AccountConfig{AdminEmail: "a@example.org", AdminPassword: "configured"}))
	for _, bad := range []config.AccountConfig{
		{AdminPassword: "configured"},
		{AdminEmail: "a@example.org"},
		{AdminEmail: "a@example.org", AdminPassword: sampleAdminPassword},
	} {
		assert.Error(t, checkAdminAccount(bad))
	}
}
