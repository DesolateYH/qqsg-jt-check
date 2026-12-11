package webapp

import (
	"errors"
	"image"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

func (a *App) ensureTemplateStore() *TemplateStore {
	if a.template != nil {
		return a.template
	}
	if a.dataPath == "" {
		return nil
	}
	ts := NewTemplateStore(a.dataPath)
	_ = ts.Load()
	a.template = ts
	return ts
}

func (a *App) handleGetTemplate(c *gin.Context) {
	ts := a.ensureTemplateStore()
	if ts == nil {
		fail(c, http.StatusInternalServerError, 5001, "模板存储未初始化")
		return
	}
	ok(c, ts.Get())
}

func (a *App) handleTemplateFromBatch(c *gin.Context) {
	ts := a.ensureTemplateStore()
	if ts == nil {
		fail(c, http.StatusInternalServerError, 5001, "模板存储未初始化")
		return
	}
	var req struct {
		BatchID string `json:"batch_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "请求参数错误")
		return
	}
	batchID := strings.TrimSpace(req.BatchID)
	if batchID == "" {
		ids := a.store.DistinctBatchIDs()
		if len(ids) == 0 {
			fail(c, http.StatusBadRequest, 4002, "当前没有可用批次")
			return
		}
		batchID = ids[0]
	}
	tpl, err := ts.BuildFromBatch(batchID, a.store, a.dataPath)
	if err != nil {
		fail(c, http.StatusBadRequest, 4003, err.Error())
		return
	}
	AddUILog("已从批次 %s 设为基准模板（共 %d 名成员）", batchID, len(tpl.Members))
	ok(c, tpl)
}

func (a *App) handleTemplateAddMember(c *gin.Context) {
	ts := a.ensureTemplateStore()
	if ts == nil {
		fail(c, http.StatusInternalServerError, 5001, "模板存储未初始化")
		return
	}
	var req struct {
		CanonicalName string   `json:"canonical_name"`
		Aliases       []string `json:"aliases"`
		FromBatchID   string   `json:"from_batch_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "请求参数错误")
		return
	}
	name := strings.TrimSpace(req.CanonicalName)
	if name == "" {
		fail(c, http.StatusBadRequest, 4002, "成员名称不能为空")
		return
	}

	var cropImg image.Image
	batchID := strings.TrimSpace(req.FromBatchID)
	if batchID == "" {
		if h, err := readHealthReport(a.dataPath); err == nil && h.BatchID != "" {
			batchID = h.BatchID
		}
	}
	if batchID != "" {
		cropImg = ExtractMemberCropFromBatch(name, batchID, a.dataPath)
	}

	m, err := ts.AddMember(name, req.Aliases, cropImg)
	if err != nil {
		fail(c, http.StatusBadRequest, 4003, err.Error())
		return
	}
	AddUILog("模板新增成员：%s", m.CanonicalName)
	ok(c, m)
}

func (a *App) handleTemplateUpdateMember(c *gin.Context) {
	ts := a.ensureTemplateStore()
	if ts == nil {
		fail(c, http.StatusInternalServerError, 5001, "模板存储未初始化")
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		fail(c, http.StatusBadRequest, 4001, "成员 ID 不能为空")
		return
	}
	var req struct {
		CanonicalName  string   `json:"canonical_name"`
		Aliases        []string `json:"aliases"`
		SyncRecords    *bool    `json:"sync_records"`
		KeepOldAsAlias *bool    `json:"keep_old_as_alias"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "请求参数错误")
		return
	}
	syncRecords := true
	if req.SyncRecords != nil {
		syncRecords = *req.SyncRecords
	}
	keepOld := true
	if req.KeepOldAsAlias != nil {
		keepOld = *req.KeepOldAsAlias
	}

	oldName, updated, err := ts.UpdateMember(id, req.CanonicalName, req.Aliases, keepOld)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fail(c, http.StatusNotFound, 4041, "模板成员不存在")
			return
		}
		fail(c, http.StatusBadRequest, 4003, err.Error())
		return
	}

	renamedRecords := 0
	if syncRecords && oldName != "" && oldName != updated.CanonicalName {
		n, rerr := a.store.RenameMember(oldName, updated.CanonicalName, keepOld)
		if rerr != nil {
			fail(c, http.StatusInternalServerError, 5002, "同步更新历史记录失败: "+rerr.Error())
			return
		}
		renamedRecords = n
		if n > 0 {
			a.triggerPush()
		}
	}
	if oldName != updated.CanonicalName {
		AddUILog("模板改名：%q → %q（同步记录 %d 条）", oldName, updated.CanonicalName, renamedRecords)
	} else {
		AddUILog("模板更新成员：%s（别名 %d 个）", updated.CanonicalName, len(updated.Aliases))
	}
	ok(c, gin.H{
		"member":          updated,
		"renamed_records": renamedRecords,
	})
}

func (a *App) handleTemplateDeleteMember(c *gin.Context) {
	ts := a.ensureTemplateStore()
	if ts == nil {
		fail(c, http.StatusInternalServerError, 5001, "模板存储未初始化")
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		fail(c, http.StatusBadRequest, 4001, "成员 ID 不能为空")
		return
	}
	if err := ts.DeleteMember(id); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fail(c, http.StatusNotFound, 4041, "模板成员不存在")
			return
		}
		fail(c, http.StatusInternalServerError, 5002, err.Error())
		return
	}
	AddUILog("模板删除成员：%s", id)
	ok(c, gin.H{"deleted": id})
}

func (a *App) handleTemplateClear(c *gin.Context) {
	ts := a.ensureTemplateStore()
	if ts == nil {
		fail(c, http.StatusInternalServerError, 5001, "模板存储未初始化")
		return
	}
	if err := ts.Clear(); err != nil {
		fail(c, http.StatusInternalServerError, 5002, "清空模板失败")
		return
	}
	AddUILog("已清空基准模板")
	ok(c, gin.H{"cleared": true})
}

func (a *App) handleServeTemplateCrop(c *gin.Context) {
	ts := a.ensureTemplateStore()
	if ts == nil {
		fail(c, http.StatusInternalServerError, 5001, "模板存储未初始化")
		return
	}
	file := strings.TrimSpace(c.Param("file"))
	if file == "" || strings.ContainsAny(file, "/\\") || strings.Contains(file, "..") || filepath.Ext(strings.ToLower(file)) != ".png" {
		fail(c, http.StatusBadRequest, 4001, "非法切片文件名")
		return
	}
	abs := filepath.Clean(filepath.Join(ts.CropsDir(), file))
	if filepath.Dir(abs) != filepath.Clean(ts.CropsDir()) {
		fail(c, http.StatusForbidden, 4003, "不允许访问该路径")
		return
	}
	if _, err := os.Stat(abs); err != nil {
		fail(c, http.StatusNotFound, 4041, "切片不存在")
		return
	}
	c.File(abs)
}

func (a *App) handleGetOCRHealth(c *gin.Context) {
	h, err := readHealthReport(a.dataPath)
	if err != nil {
		fail(c, http.StatusInternalServerError, 5001, "读取体检报告失败")
		return
	}
	ok(c, h)
}
