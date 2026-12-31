package orchestrator

import (
	"context"
	"fmt"

	"github.com/justmike1/arbetern/config"
	"github.com/justmike1/arbetern/internal/kube"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/subscriptions"
	"github.com/justmike1/arbetern/subscriptions/claude"
	"github.com/justmike1/arbetern/subscriptions/kubepods"
)

const subscriptionsUserAgent = "arbetern/subscriptions"

func openSubscriptions(ctx context.Context, cfg config.Runtime, state *store.Backend) (*subscriptions.Registry, error) {
	if !cfg.SubscriptionsEnabled {
		return nil, nil
	}
	kc, err := kube.InCluster(kube.ServiceAccountDir, subscriptionsUserAgent)
	if err != nil {
		return nil, fmt.Errorf("subscription pods need arbetern's service account token: %w", err)
	}
	providers := []subscriptions.Provider{claude.Provider{}}
	pods, err := kubepods.New(kubepods.Config{Kube: kc, Namespace: cfg.SubscriptionsNamespace, Templates: cfg.SubscriptionsTemplates, Providers: providers})
	if err != nil {
		return nil, err
	}
	r, err := subscriptions.New(ctx, subscriptions.Config{State: state, Pods: pods, Providers: providers, Max: cfg.SubscriptionsMax})
	if err != nil {
		return nil, err
	}
	logger.Info("people may connect their own subscriptions", logs.CountAttr(r.Count()), logs.LimitAttr(cfg.SubscriptionsMax))
	return r, nil
}

func (rt *Runtime) covered(person, model string) bool {
	return rt.Subscriptions.Serves(person, llm.APIMessages, model)
}
