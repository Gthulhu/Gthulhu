package service

import (
	"context"
	"testing"
	"time"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/Gthulhu/api/manager/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func readResourceEvents(t *testing.T, stream *serviceTestStream, expected ...string) {
	t.Helper()
	got := make([]string, 0, len(expected))
	for range expected {
		frame := stream.readFrame(t, time.Second)
		require.NotNil(t, frame, "expected resource.changed event")
		require.Equal(t, events.EventResourceChanged, frame.event)
		data, ok := frame.data["data"].(map[string]any)
		require.True(t, ok, "resource.changed data: %#v", frame.data["data"])
		resource, ok := data["resource"].(string)
		require.True(t, ok, "resource name: %#v", data)
		got = append(got, resource)
	}
	assert.ElementsMatch(t, expected, got)
	stream.noFrame(t, 50*time.Millisecond)
}

func TestNodePolicyWritesPublishPolicyAndIntentEvents(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		svc := &Service{}
		stream := startServiceEventStream(t, svc)
		k8s := domain.NewMockK8SAdapter(t)
		repo := domain.NewMockRepository(t)
		k8s.EXPECT().QueryNodesBySelectors(mock.Anything, mock.Anything).
			Return([]*domain.Node{{Name: "node-a"}}, nil).Once()
		repo.EXPECT().InsertNodePolicyAndIntents(mock.Anything, mock.Anything, mock.Anything).
			Return(nil).Once()
		k8s.EXPECT().QueryDecisionMakerPods(mock.Anything, mock.Anything).
			Return([]*domain.DecisionMakerPod{}, nil).Once()
		svc.K8SAdapter = k8s
		svc.Repo = repo
		policy := &domain.NodeSchedulingPolicy{
			NodeSelectors: []domain.LabelSelector{{Key: "pool", Value: "gpu"}},
			CommandRegex:  "worker",
		}
		require.NoError(t, svc.CreateNodeSchedulingPolicy(context.Background(), newTestClaims(t), policy))
		readResourceEvents(t, stream, events.ResourceNodeSchedulingPolicies, events.ResourceNodeSchedulingIntents)
	})

	t.Run("update", func(t *testing.T) {
		svc := &Service{}
		stream := startServiceEventStream(t, svc)
		k8s := domain.NewMockK8SAdapter(t)
		repo := domain.NewMockRepository(t)
		claims := newTestClaims(t)
		ownerID, err := claims.GetBsonObjectUID()
		require.NoError(t, err)
		policyID := bson.NewObjectID()
		repo.EXPECT().QueryNodePolicies(mock.Anything, mock.Anything).
			Run(func(_ context.Context, opt *domain.QueryNodePolicyOptions) {
				opt.Result = []*domain.NodeSchedulingPolicy{{BaseEntity: domain.BaseEntity{ID: policyID, CreatorID: ownerID}}}
			}).Return(nil).Once()
		k8s.EXPECT().QueryNodesBySelectors(mock.Anything, mock.Anything).
			Return([]*domain.Node{{Name: "node-a"}}, nil).Once()
		repo.EXPECT().QueryNodeIntents(mock.Anything, mock.Anything).
			Run(func(_ context.Context, opt *domain.QueryNodeIntentOptions) {
				opt.Result = nil
			}).Return(nil).Once()
		repo.EXPECT().UpdateNodePolicy(mock.Anything, mock.Anything).Return(nil).Once()
		repo.EXPECT().DeleteNodeIntentsByPolicyID(mock.Anything, policyID).Return(nil).Once()
		repo.EXPECT().InsertNodeIntents(mock.Anything, mock.Anything).Return(nil).Once()
		k8s.EXPECT().QueryDecisionMakerPods(mock.Anything, mock.Anything).
			Return([]*domain.DecisionMakerPod{}, nil).Once()
		svc.K8SAdapter = k8s
		svc.Repo = repo
		policy := &domain.NodeSchedulingPolicy{
			NodeSelectors: []domain.LabelSelector{{Key: "pool", Value: "gpu"}},
			CommandRegex:  "worker",
		}
		require.NoError(t, svc.UpdateNodeSchedulingPolicy(context.Background(), claims, policyID.Hex(), policy))
		readResourceEvents(t, stream, events.ResourceNodeSchedulingPolicies, events.ResourceNodeSchedulingIntents)
	})

	t.Run("delete", func(t *testing.T) {
		svc := &Service{}
		stream := startServiceEventStream(t, svc)
		repo := domain.NewMockRepository(t)
		claims := newTestClaims(t)
		ownerID, err := claims.GetBsonObjectUID()
		require.NoError(t, err)
		policyID := bson.NewObjectID()
		repo.EXPECT().QueryNodePolicies(mock.Anything, mock.Anything).
			Run(func(_ context.Context, opt *domain.QueryNodePolicyOptions) {
				opt.Result = []*domain.NodeSchedulingPolicy{{BaseEntity: domain.BaseEntity{ID: policyID, CreatorID: ownerID}}}
			}).Return(nil).Once()
		repo.EXPECT().QueryNodeIntents(mock.Anything, mock.Anything).
			Run(func(_ context.Context, opt *domain.QueryNodeIntentOptions) {
				opt.Result = nil
			}).Return(nil).Once()
		repo.EXPECT().DeleteNodeIntentsByPolicyID(mock.Anything, policyID).Return(nil).Once()
		repo.EXPECT().DeleteNodePolicy(mock.Anything, policyID).Return(nil).Once()
		svc.Repo = repo
		require.NoError(t, svc.DeleteNodeSchedulingPolicy(context.Background(), claims, policyID.Hex()))
		readResourceEvents(t, stream, events.ResourceNodeSchedulingPolicies, events.ResourceNodeSchedulingIntents)
	})
}

func TestStrategyWritesPublishStrategyAndIntentEvents(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		svc := &Service{}
		stream := startServiceEventStream(t, svc)
		k8s := domain.NewMockK8SAdapter(t)
		repo := domain.NewMockRepository(t)
		k8s.EXPECT().QueryPods(mock.Anything, mock.Anything).
			Return([]*domain.Pod{{Name: "pod-a", PodID: "pod-a", NodeID: "node-a", K8SNamespace: "default"}}, nil).Once()
		repo.EXPECT().InsertStrategyAndIntents(mock.Anything, mock.Anything, mock.Anything).
			Return(nil).Once()
		k8s.EXPECT().QueryDecisionMakerPods(mock.Anything, mock.Anything).
			Return([]*domain.DecisionMakerPod{}, nil).Once()
		svc.K8SAdapter = k8s
		svc.Repo = repo
		strategy := &domain.ScheduleStrategy{K8sNamespace: []string{"default"}, CommandRegex: "worker"}
		require.NoError(t, svc.CreateScheduleStrategy(context.Background(), newTestClaims(t), strategy))
		readResourceEvents(t, stream, events.ResourceStrategies, events.ResourceIntents)
	})

	t.Run("update", func(t *testing.T) {
		svc := &Service{}
		stream := startServiceEventStream(t, svc)
		k8s := domain.NewMockK8SAdapter(t)
		repo := domain.NewMockRepository(t)
		claims := newTestClaims(t)
		ownerID, err := claims.GetBsonObjectUID()
		require.NoError(t, err)
		strategyID := bson.NewObjectID()
		repo.EXPECT().QueryStrategies(mock.Anything, mock.Anything).
			Run(func(_ context.Context, opt *domain.QueryStrategyOptions) {
				opt.Result = []*domain.ScheduleStrategy{{BaseEntity: domain.BaseEntity{ID: strategyID, CreatorID: ownerID}}}
			}).Return(nil).Once()
		k8s.EXPECT().QueryPods(mock.Anything, mock.Anything).
			Return([]*domain.Pod{{Name: "pod-a", PodID: "pod-a", NodeID: "node-a", K8SNamespace: "default"}}, nil).Once()
		repo.EXPECT().QueryIntents(mock.Anything, mock.Anything).
			Run(func(_ context.Context, opt *domain.QueryIntentOptions) {
				opt.Result = nil
			}).Return(nil).Once()
		repo.EXPECT().UpdateStrategy(mock.Anything, mock.Anything).Return(nil).Once()
		repo.EXPECT().DeleteIntentsByStrategyID(mock.Anything, strategyID).Return(nil).Once()
		repo.EXPECT().InsertIntents(mock.Anything, mock.Anything).Return(nil).Once()
		k8s.EXPECT().QueryDecisionMakerPods(mock.Anything, mock.Anything).
			Return([]*domain.DecisionMakerPod{}, nil).Once()
		svc.K8SAdapter = k8s
		svc.Repo = repo
		strategy := &domain.ScheduleStrategy{K8sNamespace: []string{"default"}, CommandRegex: "worker"}
		require.NoError(t, svc.UpdateScheduleStrategy(context.Background(), claims, strategyID.Hex(), strategy))
		readResourceEvents(t, stream, events.ResourceStrategies, events.ResourceIntents)
	})

	t.Run("delete", func(t *testing.T) {
		svc := &Service{}
		stream := startServiceEventStream(t, svc)
		repo := domain.NewMockRepository(t)
		claims := newTestClaims(t)
		ownerID, err := claims.GetBsonObjectUID()
		require.NoError(t, err)
		strategyID := bson.NewObjectID()
		repo.EXPECT().QueryStrategies(mock.Anything, mock.Anything).
			Run(func(_ context.Context, opt *domain.QueryStrategyOptions) {
				opt.Result = []*domain.ScheduleStrategy{{BaseEntity: domain.BaseEntity{ID: strategyID, CreatorID: ownerID}}}
			}).Return(nil).Once()
		repo.EXPECT().QueryIntents(mock.Anything, mock.Anything).
			Run(func(_ context.Context, opt *domain.QueryIntentOptions) {
				opt.Result = nil
			}).Return(nil).Once()
		repo.EXPECT().DeleteIntentsByStrategyID(mock.Anything, strategyID).Return(nil).Once()
		repo.EXPECT().DeleteStrategy(mock.Anything, strategyID).Return(nil).Once()
		svc.Repo = repo
		require.NoError(t, svc.DeleteScheduleStrategy(context.Background(), claims, strategyID.Hex()))
		readResourceEvents(t, stream, events.ResourceStrategies, events.ResourceIntents)
	})
}
