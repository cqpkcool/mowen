package impl

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

type fakeWorkersDAO struct {
	created *services.Worker
}

func (f *fakeWorkersDAO) Create(w *services.Worker) (*services.Worker, error) {
	f.created = w
	return w, nil
}
func (f *fakeWorkersDAO) FindByID(id string) (*services.Worker, error)    { return nil, nil }
func (f *fakeWorkersDAO) FindByName(name string) (*services.Worker, error) { return nil, nil }
func (f *fakeWorkersDAO) List() ([]*services.Worker, error)               { return nil, nil }
func (f *fakeWorkersDAO) Update(w *services.Worker) (*services.Worker, error) { return w, nil }
func (f *fakeWorkersDAO) Delete(id string) error                          { return nil }
func (f *fakeWorkersDAO) Toggle(id string) (bool, error)                  { return true, nil }
func (f *fakeWorkersDAO) UpdateDefaultSession(workerID, sessionID string) error { return nil }

type fakeModelConfigDAO struct {
	global *services.GlobalDefaultModelRow
}

func (f *fakeModelConfigDAO) Create(r *services.ModelConfigRow) (*services.ModelConfigRow, error) {
	return r, nil
}
func (f *fakeModelConfigDAO) FindByID(id string) (*services.ModelConfigRow, error)     { return nil, nil }
func (f *fakeModelConfigDAO) List() ([]*services.ModelConfigRow, error)                { return nil, nil }
func (f *fakeModelConfigDAO) Update(r *services.ModelConfigRow) (*services.ModelConfigRow, error) {
	return r, nil
}
func (f *fakeModelConfigDAO) Delete(id string) error                                   { return nil }
func (f *fakeModelConfigDAO) EnsureBuiltIns()                                          {}
func (f *fakeModelConfigDAO) GetGlobalDefault() (*services.GlobalDefaultModelRow, error) {
	return f.global, nil
}
func (f *fakeModelConfigDAO) SaveGlobalDefault(r *services.GlobalDefaultModelRow) error {
	f.global = r
	return nil
}

// TestCreateWorkerTool_DefaultWorkdir 验证 AI 自主创建 worker 时，未传 workingDir
// 也默认 ./.mowen/workspace/<拼音大写> 并自动在磁盘创建目录。
func TestCreateWorkerTool_DefaultWorkdir(t *testing.T) {
	dao := &fakeWorkersDAO{}
	tool := NewCreateWorkerTool(nil, dao, nil)

	args := jsonx.NewObject().Put("name", "张三").Put("role", "测试角色")
	if _, err := tool.Execute(args, nil); err != nil {
		t.Fatal(err)
	}
	if dao.created == nil {
		t.Fatal("worker 未创建")
	}
	const want = "./.mowen/workspace/ZHANGSAN"
	if dao.created.WorkingDir != want {
		t.Fatalf("WorkingDir = %q, want %q", dao.created.WorkingDir, want)
	}
	abs, _ := filepath.Abs("./.mowen/workspace/ZHANGSAN")
	if _, statErr := os.Stat(abs); statErr != nil {
		t.Fatalf("工作目录未自动创建: %v", statErr)
	}
	defer os.RemoveAll("./.mowen/workspace")
}

// TestCreateWorkerTool_ExplicitWorkdir 验证显式指定 workingDir 时被原样采用（不被拼音默认覆盖）。
func TestCreateWorkerTool_ExplicitWorkdir(t *testing.T) {
	dao := &fakeWorkersDAO{}
	tool := NewCreateWorkerTool(nil, dao, nil)

	args := jsonx.NewObject().Put("name", "backend").Put("workingDir", "./workspace/CUSTOM_WD")
	if _, err := tool.Execute(args, nil); err != nil {
		t.Fatal(err)
	}
	if dao.created.WorkingDir != "./workspace/CUSTOM_WD" {
		t.Fatalf("WorkingDir = %q, want ./workspace/CUSTOM_WD", dao.created.WorkingDir)
	}
	defer os.RemoveAll("./workspace")
}

// TestCreateWorkerTool_ModelConfigFromGlobalDefault 验证 create_worker 未传 modelConfig 时，
// 自动从全局默认模型配置复制完整独立副本；传入部分字段时仅覆盖指定字段，其余仍来自默认配置。
func TestCreateWorkerTool_ModelConfigFromGlobalDefault(t *testing.T) {
	dao := &fakeWorkersDAO{}
	global := &services.GlobalDefaultModelRow{
		Provider:    "deepseek",
		Model:       "Qwen3.5-35B-A3B-8bit",
		BaseURL:     "http://localhost:8000/v1",
		APIKey:      "sk-global",
		Temperature: 0.7,
		MaxTokens:   100000,
		Thinking:    true,
	}
	mcfg := &fakeModelConfigDAO{global: global}
	tool := NewCreateWorkerTool(nil, dao, mcfg)

	args := jsonx.NewObject().Put("name", "frontend_dev").Put("role", "前端开发")
	if _, err := tool.Execute(args, nil); err != nil {
		t.Fatal(err)
	}
	if dao.created == nil {
		t.Fatal("worker 未创建")
	}
	o := jsonx.ParseObject(dao.created.ModelConfig)
	if o.Str("provider") != "deepseek" {
		t.Fatalf("provider = %q, want deepseek", o.Str("provider"))
	}
	if o.Str("model") != "Qwen3.5-35B-A3B-8bit" {
		t.Fatalf("model = %q, want Qwen3.5-35B-A3B-8bit", o.Str("model"))
	}
	if o.Str("baseUrl") != "http://localhost:8000/v1" {
		t.Fatalf("baseUrl = %q, want http://localhost:8000/v1", o.Str("baseUrl"))
	}
	if o.Str("apiKey") != "sk-global" {
		t.Fatalf("apiKey 未从全局默认复制，got %q", o.Str("apiKey"))
	}

	// 部分覆盖：只改 model，其余保留默认
	dao2 := &fakeWorkersDAO{}
	tool2 := NewCreateWorkerTool(nil, dao2, mcfg)
	args2 := jsonx.NewObject().Put("name", "backend_dev").
		Put("modelConfig", jsonx.NewObject().Put("model", "custom-model"))
	if _, err := tool2.Execute(args2, nil); err != nil {
		t.Fatal(err)
	}
	o2 := jsonx.ParseObject(dao2.created.ModelConfig)
	if o2.Str("model") != "custom-model" {
		t.Fatalf("override model = %q, want custom-model", o2.Str("model"))
	}
	if o2.Str("provider") != "deepseek" {
		t.Fatalf("provider 在部分覆盖后丢失，got %q", o2.Str("provider"))
	}
	if o2.Str("apiKey") != "sk-global" {
		t.Fatalf("apiKey 在部分覆盖后丢失，got %q", o2.Str("apiKey"))
	}

	defer os.RemoveAll("./workspace")
}
