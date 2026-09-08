package impl

import (
	"database/sql"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// newTeamTestStore 构造临时库（schema 已应用，含 teams / team_members）。
func newTeamTestStore(t *testing.T) *DataStore {
	t.Helper()
	ds, err := NewDataStore(t.TempDir() + "/team_test.db")
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	return ds
}

func TestTeamDao_CRUD(t *testing.T) {
	ds := newTeamTestStore(t)
	teams := NewTeamDao(ds)

	if teams.ExistsByName("alpha") {
		t.Fatal("初始不应存在 alpha")
	}
	created, err := teams.Create(&services.Team{Name: "alpha", Description: "d1", SystemPrompt: "sp"})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if created.ID == "" {
		t.Fatal("创建后应分配 ID")
	}
	if !teams.ExistsByID(created.ID) || !teams.ExistsByName("alpha") {
		t.Fatal("创建后应存在")
	}

	// 重复名 → DUPLICATE_NAME
	if _, err := teams.Create(&services.Team{Name: "alpha"}); err == nil {
		t.Fatal("重复名应报错")
	} else if be := common.AsBizError(err); be == nil || be.Code != common.CodeDuplicateName {
		t.Fatalf("重复名应返回 DUPLICATE_NAME，实际: %v", err)
	}

	// 查询
	got := teams.FindByID(created.ID)
	if got == nil || got.Description != "d1" || got.SystemPrompt != "sp" {
		t.Fatalf("查询字段不符: %+v", got)
	}

	// 更新
	got.Description = "d2"
	got.SystemPrompt = "sp2"
	upd, err := teams.Update(got)
	if err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	if upd.Description != "d2" || upd.SystemPrompt != "sp2" {
		t.Fatalf("更新未生效: %+v", upd)
	}

	// 不存在更新
	if _, err := teams.Update(&services.Team{ID: "nope", Name: "x"}); err == nil {
		t.Fatalf("更新不存在应报错")
	} else if be := common.AsBizError(err); be == nil || be.Code != common.CodeNotFound {
		t.Fatalf("更新不存在应返回 NOT_FOUND，实际 err=%v", err)
	}

	// 列表非空
	if len(teams.FindAll()) != 1 {
		t.Fatal("FindAll 应返回 1 条")
	}

	// 删除
	if err := teams.Delete(created.ID); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	if teams.FindByID(created.ID) != nil {
		t.Fatal("删除后不应存在")
	}
	if err := teams.Delete(created.ID); err == nil {
		t.Fatalf("重复删除应报错")
	} else if be := common.AsBizError(err); be == nil || be.Code != common.CodeNotFound {
		t.Fatalf("重复删除应返回 NOT_FOUND，实际 err=%v", err)
	}
}

func TestTeamMemberDao_CRUD_AndCascade(t *testing.T) {
	ds := newTeamTestStore(t)
	teams := NewTeamDao(ds)
	members := NewTeamMemberDao(ds)

	team, err := teams.Create(&services.Team{Name: "t1"})
	if err != nil {
		t.Fatalf("创建团队失败: %v", err)
	}
	// team_members.worker_id 引用 workers(id) ON DELETE RESTRICT，必须有真实 worker 行。
	seedWorker := func(id, name string) {
		if e := ds.Exec(func(db *sql.DB) error {
			_, err := db.Exec(
				"INSERT INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)",
				id, name, 1, 1)
			return err
		}); e != nil {
			t.Fatalf("seed worker %s 失败: %v", id, e)
		}
	}
	widA := "worker-A"
	widB := "worker-B"
	seedWorker(widA, "A")
	seedWorker(widB, "B")

	members.Save(&services.TeamMember{TeamID: team.ID, WorkerID: widA, RoleInTeam: "lead", Priority: 10})
	members.Save(&services.TeamMember{TeamID: team.ID, WorkerID: widB, RoleInTeam: "dev", Priority: 5})
	if members.CountByTeam(team.ID) != 2 {
		t.Fatal("应有 2 名成员")
	}
	if !members.Exists(team.ID, widA) {
		t.Fatal("widA 应存在")
	}

	// 按团队列出（priority 高者在前）
	list := members.ListByTeam(team.ID)
	if len(list) != 2 || list[0].WorkerID != widA {
		t.Fatalf("ListByTeam 排序/数量不符: %+v", list)
	}

	// 按 worker 列出
	if len(members.ListByWorker(widB)) != 1 {
		t.Fatal("ListByWorker 应返回 1 条")
	}

	// 更新（upsert）：改 priority
	members.Save(&services.TeamMember{TeamID: team.ID, WorkerID: widB, Priority: 99})
	if members.Find(team.ID, widB).Priority != 99 {
		t.Fatal("upsert 应更新 priority")
	}

	// 删除成员
	members.Delete(team.ID, widA)
	if members.Exists(team.ID, widA) {
		t.Fatal("widA 删除后应不存在")
	}
	if members.CountByTeam(team.ID) != 1 {
		t.Fatal("删除后应有 1 名成员")
	}

	// RESTRICT：成员仍在队时删除其 worker 应被外键拒绝
	if e := ds.Exec(func(db *sql.DB) error {
		_, err := db.Exec("DELETE FROM workers WHERE id=?", widB)
		return err
	}); e == nil {
		t.Fatal("删除仍在团队中的 worker 应被 RESTRICT 外键拒绝")
	}

	// 团队删除 → 成员 CASCADE 清理
	if err := teams.Delete(team.ID); err != nil {
		t.Fatalf("删除团队失败: %v", err)
	}
	if members.CountByTeam(team.ID) != 0 {
		t.Fatal("团队删除后成员应级联清空")
	}
}
