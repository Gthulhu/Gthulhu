package domain

import "errors"

var (
	ErrNotFound      = errors.New("not found")
	ErrNoKubeConfig  = errors.New("kubernetes configuration not provided")
	ErrNilQueryInput = errors.New("query options is nil")
	ErrNoClient      = errors.New("kubernetes client is not initialized")

	// ErrEmptyDRASelector is returned for a DRA selector that would match every DRA device.
	ErrEmptyDRASelector = errors.New("empty DRA selector: set driver, deviceClass or an attribute key")
	// ErrNodePolicyCRDRejected is returned when the API server's NodeSchedulingPolicy schema does not
	// accept a policy, usually because the CRD is older than the Manager.
	ErrNodePolicyCRDRejected = errors.New("the cluster's NodeSchedulingPolicy CRD does not accept this policy; update the CRD to match this Manager version")
)
