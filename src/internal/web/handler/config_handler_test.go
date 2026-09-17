package handler

import (
	"testing"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// stubModelConfigDao 仅实现 probe 所需的 IModelConfigDao 子集。
type stubModelConfigDao struct {
	global *daosvc.GlobalDefaultModelRow
}

func (s *stubModelConfigDao) Create(r *daosvc.ModelConfigRow) (*daosvc.ModelConfigRow, error) { return r, nil }
func (s *stubModelConfigDao) FindByID(id string) (*daosvc.ModelConfigRow, error)               { return nil, nil }
func (s *stubModelConfigDao) List() ([]*daosvc.ModelConfigRow, error)                          { return nil, nil }
func (s *stubModelConfigDao) Update(r *daosvc.ModelConfigRow) (*daosvc.ModelConfigRow, error)  { return r, nil }
func (s *stubModelConfigDao) Delete(id string) error                                           { return nil }
func (s *stubModelConfigDao) EnsureBuiltIns()                                                  {}
func (s *stubModelConfigDao) GetGlobalDefault() (*daosvc.GlobalDefaultModelRow, error)          { return s.global, nil }
func (s *stubModelConfigDao) SaveGlobalDefault(r *daosvc.GlobalDefaultModelRow) error           { return nil }

// stubWorkersDao 仅实现 probe 所需的 IWorkersDao 子集。
type stubWorkersDao struct {
	worker *daosvc.Worker
}

func (s *stubWorkersDao) Create(w *daosvc.Worker) (*daosvc.Worker, error)      { return w, nil }
func (s *stubWorkersDao) FindByID(id string) (*daosvc.Worker, error)           { return s.worker, nil }
func (s *stubWorkersDao) FindByName(name string) (*daosvc.Worker, error)       { return nil, nil }
func (s *stubWorkersDao) List() ([]*daosvc.Worker, error)                      { return nil, nil }
func (s *stubWorkersDao) Update(w *daosvc.Worker) (*daosvc.Worker, error)      { return w, nil }
func (s *stubWorkersDao) Delete(id string) error                              { return nil }
func (s *stubWorkersDao) UpdateDefaultSession(workerID, sessionID string) error { return nil }

func workerWithModelConfig(o jsonx.Object) *daosvc.Worker {
	return &daosvc.Worker{ID: "w1", ModelConfig: o.String()}
}

func TestResolveProbeModelConfig_WithWorkerUsesWorkerKey(t *testing.T) {
	global := &daosvc.GlobalDefaultModelRow{
		Provider: "global-p", BaseURL: "http://global/v1", APIKey: "global-key",
	}
	h := NewConfigHandler(&stubModelConfigDao{global: global}, &stubWorkersDao{
		worker: workerWithModelConfig(jsonx.ParseObject(`{"provider":"mlx","baseUrl":"http://mlx/v1","apiKey":"mlx-key"}`)),
	})

	body := jsonx.ParseObject(`{"workerId":"w1","baseUrl":"http://mlx-new/v1"}`)
	mc := h.resolveProbeModelConfig(body)

	if mc.Provider != "mlx" {
		t.Fatalf("provider want mlx, got %s", mc.Provider)
	}
	if mc.BaseURL != "http://mlx-new/v1" {
		t.Fatalf("baseUrl want http://mlx-new/v1, got %s", mc.BaseURL)
	}
	if mc.APIKey != "mlx-key" {
		t.Fatalf("apiKey want worker key, got %s", mc.APIKey)
	}
}

func TestResolveProbeModelConfig_WorkerInheritFallsBackToGlobal(t *testing.T) {
	global := &daosvc.GlobalDefaultModelRow{
		Provider: "global-p", BaseURL: "http://global/v1", APIKey: "global-key",
	}
	h := NewConfigHandler(&stubModelConfigDao{global: global}, &stubWorkersDao{
		worker: workerWithModelConfig(jsonx.ParseObject(`{"inherit":true}`)),
	})

	body := jsonx.ParseObject(`{"workerId":"w1","baseUrl":"http://body/v1"}`)
	mc := h.resolveProbeModelConfig(body)

	if mc.APIKey != "global-key" {
		t.Fatalf("apiKey want global key, got %s", mc.APIKey)
	}
	if mc.BaseURL != "http://body/v1" {
		t.Fatalf("baseUrl want body override, got %s", mc.BaseURL)
	}
}

func TestResolveProbeModelConfig_NoWorkerIdUsesGlobal(t *testing.T) {
	global := &daosvc.GlobalDefaultModelRow{
		Provider: "global-p", BaseURL: "http://global/v1", APIKey: "global-key",
	}
	h := NewConfigHandler(&stubModelConfigDao{global: global}, &stubWorkersDao{})

	body := jsonx.ParseObject(`{"provider":"body-p","baseUrl":"http://body/v1"}`)
	mc := h.resolveProbeModelConfig(body)

	if mc.APIKey != "global-key" {
		t.Fatalf("apiKey want global key, got %s", mc.APIKey)
	}
	if mc.Provider != "body-p" {
		t.Fatalf("provider want body override, got %s", mc.Provider)
	}
}

func TestResolveProbeModelConfig_MaskedWorkerKeyCleared(t *testing.T) {
	global := &daosvc.GlobalDefaultModelRow{
		Provider: "global-p", BaseURL: "http://global/v1", APIKey: "global-key",
	}
	h := NewConfigHandler(&stubModelConfigDao{global: global}, &stubWorkersDao{
		worker: workerWithModelConfig(jsonx.ParseObject(`{"provider":"mlx","baseUrl":"http://mlx/v1","apiKey":"abcd****wxyz"}`)),
	})

	body := jsonx.ParseObject(`{"workerId":"w1"}`)
	mc := h.resolveProbeModelConfig(body)

	if mc.APIKey != "" {
		t.Fatalf("masked worker key should be cleared, got %s", mc.APIKey)
	}
	if mc.BaseURL != "http://mlx/v1" {
		t.Fatalf("baseUrl should still come from worker, got %s", mc.BaseURL)
	}
}

func TestResolveProbeModelConfig_WorkerMissingFallsBack(t *testing.T) {
	global := &daosvc.GlobalDefaultModelRow{
		Provider: "global-p", BaseURL: "http://global/v1", APIKey: "global-key",
	}
	h := NewConfigHandler(&stubModelConfigDao{global: global}, &stubWorkersDao{
		worker: nil,
	})

	body := jsonx.ParseObject(`{"workerId":"missing"}`)
	mc := h.resolveProbeModelConfig(body)

	if mc.APIKey != "global-key" {
		t.Fatalf("missing worker should fall back to global, got %s", mc.APIKey)
	}
}
