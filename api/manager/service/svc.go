package service

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"github.com/Gthulhu/api/config"
	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/manager/events"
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
	jwtPrivateKey, err := initRSAPrivateKey(string(params.KeyConfig.RsaPrivateKeyPem))
	if err != nil {
		return nil, fmt.Errorf("initialize RSA private key: %w", err)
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

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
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

func initRSAPrivateKey(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, fmt.Errorf("failed to decode PEM block containing private key")
	}

	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		// Try PKCS8 format
		keyInterface, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("failed to parse private key: %v", err)
		}
		var ok bool
		key, ok = keyInterface.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("private key is not RSA")
		}
	}
	return key, nil
}

func (svc Service) ListAuditLogs(ctx context.Context, opt *domain.QueryAuditLogOptions) error {
	return errors.New("not implemented")
}
