package remote

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"qqsg-jt-check/internal/model"
)

func (s *Server) handlePush(c *gin.Context) {
	if s.apiKey != "" {
		key := strings.TrimSpace(c.GetHeader("X-API-Key"))
		if key != s.apiKey {
			fail(c, http.StatusUnauthorized, 4010, "invalid api key")
			return
		}
	}

	var data model.PersistedData
	if err := c.ShouldBindJSON(&data); err != nil {
		fail(c, http.StatusBadRequest, 4001, "invalid request body")
		return
	}

	if err := s.store.ReplaceAll(data); err != nil {
		fail(c, http.StatusInternalServerError, 5001, "failed to save data")
		return
	}

	ok(c, gin.H{
		"records":      len(data.Records),
		"aliases":      len(data.Aliases),
		"merge_audits": len(data.MergeAudits),
	})
}

func (s *Server) handleListPeople(c *gin.Context) {
	q := model.ListQuery{
		SortBy:       c.DefaultQuery("sort_by", "last_updated"),
		Order:        c.DefaultQuery("order", "desc"),
		Name:         strings.TrimSpace(c.Query("name")),
		Fuzzy:        strings.ToLower(c.DefaultQuery("fuzzy", "false")) == "true",
		UnchangedDay: parseInt(c, "unchanged_days", 0),
	}
	ok(c, s.store.ListPeople(q))
}

func (s *Server) handlePersonDetail(c *gin.Context) {
	name := strings.TrimSpace(c.Param("name"))
	if name == "" {
		fail(c, http.StatusBadRequest, 4001, "name is required")
		return
	}
	fuzzy := strings.ToLower(c.DefaultQuery("fuzzy", "false")) == "true"

	summary, batches, found := s.store.GetPerson(name, fuzzy)
	if !found {
		fail(c, http.StatusNotFound, 4041, "person not found")
		return
	}

	ok(c, gin.H{
		"summary": summary,
		"batches": batches,
	})
}

func (s *Server) handleSearch(c *gin.Context) {
	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		fail(c, http.StatusBadRequest, 4001, "q is required")
		return
	}
	results := s.store.SearchPeople(q)
	ok(c, gin.H{
		"total": len(results),
		"items": results,
	})
}

func (s *Server) handleHealth(c *gin.Context) {
	ok(c, gin.H{"status": "ok"})
}

// --- helpers ---

func ok(c *gin.Context, data interface{}) {
	c.JSON(http.StatusOK, model.APIResponse{
		Code: 0,
		Msg:  "ok",
		Data: data,
	})
}

func fail(c *gin.Context, status, code int, msg string) {
	c.JSON(status, model.APIResponse{
		Code: code,
		Msg:  msg,
		Data: nil,
	})
}

func parseInt(c *gin.Context, key string, fallback int) int {
	val := strings.TrimSpace(c.Query(key))
	if val == "" {
		return fallback
	}
	num, err := strconv.Atoi(val)
	if err != nil || num <= 0 {
		return fallback
	}
	return num
}
