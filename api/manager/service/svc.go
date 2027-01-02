package service

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"time"

	"github.com/Gthulhu/api/config"
	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/manager/events"
	"github.com/Gthulhu/api/pkg/dmauth"
	"go.uber.org/fx"
)

type Params struct {
	fx.In
	Repo          domain.Repository
	KeyConfig     config.KeyConfig
	AccountConfig config.AccountConfig
	K8SAdapter    domain.K8SAdapter
	DMAdapter     domain.DecisionMakerAdapter
	Lifecycle     fx.Lifecycle
}

func NewService(params Params) (domain.Service, error) {
	jwtPrivateKey, err := dmauth.ParsePrivateKey(params.KeyConfig.RsaPrivateKeyPem.Value())
	if err != nil {
		return nil, fmt.Errorf("key.rsa_private_key_pem: %w", err)
	}
	if err := checkAdminAccount(params.AccountConfig); err != nil {
		return nil, err
	}

	svc := &Service{
		K8SAdapter:    params.K8SAdapter,
		DMAdapter:     params.DMAdapter,
		Repo:          params.Repo,
		jwtPrivateKey: jwtPrivateKey,
		planApprovals: &planApprovals{},
		EventOptions:  events.DefaultOptions(),
		eventState:    &serviceEventState{},
	}
	svc.eventState.broker = events.NewBroker(svc, svc.EventOptions)
	if params.Lifecycle != nil {
		params.Lifecycle.Append(fx.Hook{OnStop: func(context.Context) error {
			svc.CloseEvents()
			return nil
		}})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err = svc.replaceSampleAdminPassword(ctx, params.AccountConfig)
	if err != nil {
		return nil, fmt.Errorf("replace sample admin password: %w", err)
	}
	err = svc.CreateAdminUserIfNotExists(ctx, params.AccountConfig.AdminEmail, params.AccountConfig.AdminPassword.Value())
	if err != nil {
		return nil, fmt.Errorf("create admin user if not exists: %w", err)
	}

	return svc, nil
}

type Service struct {
	K8SAdapter    domain.K8SAdapter
	DMAdapter     domain.DecisionMakerAdapter
	Repo          domain.Repository
	jwtPrivateKey *rsa.PrivateKey

	// planApprovals remembers execution-plan fingerprints served through
	// preview, per node (see execution_policy_preview.go).
	planApprovals *planApprovals

	EventOptions events.Options

	eventState *serviceEventState
}

func (svc Service) ListAuditLogs(ctx context.Context, opt *domain.QueryAuditLogOptions) error {
	return errors.New("not implemented")
}
