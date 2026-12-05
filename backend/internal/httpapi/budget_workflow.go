package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/model"
)

// meteredResolver is the workflow engine's ModelResolver: it resolves models
// like the chat registry but wraps each one so every LLM-node call is checked
// against the user's budget first and written to the ledger afterwards
// (kind "workflow"). reserve is true for top-level runs (manual, webhook): each
// call holds headroom until its usage is recorded. Chat-invoked workflows
// pass false: the calling chat run already holds the user's headroom, so a
// nested reservation would starve the tool; they are checked against the
// ledger instead, and may overshoot by the one call in flight.
func (s *Server) meteredResolver(userID string, reserve bool) func(string) (model.StreamingModel, error) {
	return s.meteredResolverKind(userID, reserve, "workflow")
}

// meteredResolverKind is meteredResolver with the ledger kind the calls are
// recorded under (deep research meters as "research").
func (s *Server) meteredResolverKind(userID string, reserve bool, kind string) func(string) (model.StreamingModel, error) {
	return func(modelName string) (model.StreamingModel, error) {
		resolve := s.workflowModels
		if resolve == nil {
			resolve = func(name string) (model.StreamingModel, error) {
				return chat.NewModelRegistry(s.modelKeys()).Resolve(chat.RunSpec{Model: name})
			}
		}
		inner, err := resolve(modelName)
		if err != nil {
			return nil, err
		}
		return &meteredModel{inner: inner, s: s, userID: userID, modelName: modelName, reserve: reserve, kind: kind}, nil
	}
}

type meteredModel struct {
	inner     model.StreamingModel
	s         *Server
	userID    string
	modelName string
	reserve   bool
	kind      string
}

func (m *meteredModel) admit(ctx context.Context) (func(), error) {
	if m.reserve {
		spec := chat.RunSpec{Model: m.modelName}
		release, denial := m.s.admit(ctx, m.userID, &spec)
		if denial != nil {
			return nil, denialError(denial)
		}
		return release, nil
	}
	if denial := m.s.budgetDenialFor(ctx, m.userID); denial != nil {
		return nil, denialError(denial)
	}
	return noRelease, nil
}

func denialError(d *budgetDenial) error { return errors.New(d.message) }

func (m *meteredModel) record(resp model.Response) {
	if m.s.deps.Usage == nil || (resp.Usage.InputTokens == 0 && resp.Usage.OutputTokens == 0) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := m.s.deps.Usage.Add(ctx, storage.UsageEvent{
		UserID: m.userID, Kind: m.kind, Model: m.modelName,
		InputTokens: resp.Usage.InputTokens, OutputTokens: resp.Usage.OutputTokens, Requests: 1,
		CostMicros: m.s.deps.Rates.ChatCostMicrosFor(m.modelName, resp.Usage.InputTokens, resp.Usage.OutputTokens),
	})
	if err != nil && m.s.deps.Log != nil {
		m.s.deps.Log.Error("record metered usage", "err", err, "kind", m.kind)
	}
}

func (m *meteredModel) Generate(ctx context.Context, req model.Request) (model.Response, error) {
	release, err := m.admit(ctx)
	if err != nil {
		return model.Response{}, err
	}
	defer release()
	resp, err := m.inner.Generate(ctx, req)
	m.record(resp)
	return resp, err
}

func (m *meteredModel) GenerateStream(ctx context.Context, req model.Request, onDelta func(model.Delta) error) (model.Response, error) {
	release, err := m.admit(ctx)
	if err != nil {
		return model.Response{}, err
	}
	defer release()
	resp, err := m.inner.GenerateStream(ctx, req, onDelta)
	m.record(resp)
	return resp, err
}
