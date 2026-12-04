package main

import (
	"crypto/subtle"
	"math/rand"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

type Server struct {
	store       *Store
	teacherPINs map[string]string
}

func NewServer(store *Store) *Server {
	pins := make(map[string]string)

	// Формат ADMIN_PINS: "Шолпан:11102,Айгерим:48291"
	rawList := strings.TrimSpace(os.Getenv("ADMIN_PINS"))
	if rawList != "" {
		for _, entry := range strings.Split(rawList, ",") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			parts := strings.SplitN(entry, ":", 2)
			if len(parts) == 2 {
				name := strings.TrimSpace(parts[0])
				code := strings.TrimSpace(parts[1])
				if code != "" {
					pins[code] = name
				}
			} else {
				pins[entry] = "Преподаватель"
			}
		}
	}

	singlePin := strings.TrimSpace(os.Getenv("ADMIN_PIN"))
	if singlePin != "" {
		if _, exists := pins[singlePin]; !exists {
			pins[singlePin] = "Преподаватель"
		}
	}
	if len(pins) == 0 {
		pins["11102"] = "Преподаватель"
	}

	return &Server{store: store, teacherPINs: pins}
}

func (srv *Server) matchTeacher(provided string) (string, bool) {
	if provided == "" {
		return "", false
	}
	for code, name := range srv.teacherPINs {
		if subtle.ConstantTimeCompare([]byte(provided), []byte(code)) == 1 {
			return name, true
		}
	}
	return "", false
}

func (srv *Server) requireAdmin(c *gin.Context) bool {
	if _, ok := srv.matchTeacher(c.GetHeader("X-Admin-Pin")); !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Неверный код доступа"})
		return false
	}
	return true
}

func (srv *Server) VerifyPIN(c *gin.Context) {
	name, ok := srv.matchTeacher(c.GetHeader("X-Admin-Pin"))
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Неверный код доступа"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "teacher": name})
}

func (srv *Server) GetState(c *gin.Context) {
	topics, err := srv.store.ListTopics()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	cfg, err := srv.store.GetSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	activeTotal := 0
	remaining := 0
	for _, t := range topics {
		if t.IsActive {
			activeTotal++
			if !t.IsDrawn {
				remaining++
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"topics":       topics,
		"settings":     cfg,
		"active_total": activeTotal,
		"remaining":    remaining,
	})
}

func (srv *Server) DrawCard(c *gin.Context) {
	var req struct {
		UnitFilter   string `json:"unit_filter"`
		ModeOverride string `json:"mode_override"`
	}
	_ = c.ShouldBindJSON(&req)

	topics, err := srv.store.ListTopics()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	cfg, err := srv.store.GetSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	mode := cfg.DrawMode
	if req.ModeOverride != "" {
		mode = req.ModeOverride
	}

	var pool []Topic
	for _, t := range topics {
		if !t.IsActive || t.IsDrawn {
			continue
		}
		if req.UnitFilter != "" && req.UnitFilter != "ALL" && t.Unit != req.UnitFilter {
			continue
		}
		pool = append(pool, t)
	}

	if len(pool) == 0 {
		c.JSON(http.StatusOK, gin.H{
			"empty":   true,
			"message": "Все билеты пройдены. Нажмите «Сбросить».",
		})
		return
	}

	var chosen Topic
	switch mode {
	case "sequential":
		chosen = pool[0]

	case "grouped_unit":
		targetUnit := cfg.LastUnit
		hasTargetUnit := false
		if targetUnit != "" {
			for _, t := range pool {
				if t.Unit == targetUnit {
					hasTargetUnit = true
					break
				}
			}
		}
		if !hasTargetUnit {
			targetUnit = pool[0].Unit
		}
		var unitPool []Topic
		for _, t := range pool {
			if t.Unit == targetUnit {
				unitPool = append(unitPool, t)
			}
		}
		chosen = unitPool[rand.Intn(len(unitPool))]

	case "no_same_category":
		var filtered []Topic
		for _, t := range pool {
			if cfg.LastUnit == "" || !strings.EqualFold(t.Unit, cfg.LastUnit) {
				filtered = append(filtered, t)
			}
		}
		if len(filtered) > 0 {
			chosen = filtered[rand.Intn(len(filtered))]
		} else {
			chosen = pool[rand.Intn(len(pool))]
		}

	default:
		chosen = pool[rand.Intn(len(pool))]
	}

	chosen.IsDrawn = true
	if err := srv.store.UpdateTopic(chosen); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	cfg.LastCategory = chosen.Category
	cfg.LastUnit = chosen.Unit
	cfg.LastTopicID = chosen.ID
	_ = srv.store.UpdateSettings(cfg)

	c.JSON(http.StatusOK, gin.H{
		"empty": false,
		"topic": chosen,
	})
}

func (srv *Server) UndrawTopic(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	if err := srv.store.SetTopicDrawn(id, false); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (srv *Server) ShuffleOrder(c *gin.Context) {
	topics, err := srv.store.ListTopics()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	rand.Shuffle(len(topics), func(i, j int) {
		topics[i], topics[j] = topics[j], topics[i]
	})
	for idx, t := range topics {
		t.SortOrder = idx + 1
		_ = srv.store.UpdateTopic(t)
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (srv *Server) ResetDeck(c *gin.Context) {
	if err := srv.store.ResetDrawn(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (srv *Server) SaveSettings(c *gin.Context) {
	var req struct {
		DrawMode     string `json:"draw_mode"`
		PrepSeconds  *int   `json:"prep_seconds"`
		SpeakSeconds *int   `json:"speak_seconds"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	cur, _ := srv.store.GetSettings()
	if req.DrawMode != "" {
		cur.DrawMode = req.DrawMode
	}
	if req.PrepSeconds != nil && *req.PrepSeconds >= 0 {
		cur.PrepSeconds = *req.PrepSeconds
	}
	if req.SpeakSeconds != nil && *req.SpeakSeconds > 0 {
		cur.SpeakSeconds = *req.SpeakSeconds
	}
	if err := srv.store.UpdateSettings(cur); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, cur)
}

func (srv *Server) CreateTopic(c *gin.Context) {
	if !srv.requireAdmin(c) {
		return
	}
	var req struct {
		TitleEN string `json:"title_en"`
		Unit    string `json:"unit"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	title := strings.TrimSpace(req.TitleEN)
	if title == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Введите вопрос"})
		return
	}
	unit := strings.TrimSpace(req.Unit)
	if unit == "" {
		unit = "Новые"
	}

	t := Topic{
		Unit:     unit,
		Category: unit,
		PartType: "Speaking",
		TitleEN:  title,
		Bullets:  []string{},
		Vocab:    []string{},
		IsActive: true,
	}
	created, err := srv.store.CreateTopic(t)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusCreated, created)
}

func (srv *Server) UpdateTopic(c *gin.Context) {
	if !srv.requireAdmin(c) {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	var req struct {
		TitleEN string `json:"title_en"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	title := strings.TrimSpace(req.TitleEN)
	if title == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Вопрос не может быть пустым"})
		return
	}

	topics, err := srv.store.ListTopics()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	for _, existing := range topics {
		if existing.ID == id {
			existing.TitleEN = title
			if err := srv.store.UpdateTopic(existing); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
			c.JSON(http.StatusOK, existing)
			return
		}
	}
	c.JSON(http.StatusNotFound, gin.H{"error": "Вопрос не найден"})
}

func (srv *Server) DeleteTopic(c *gin.Context) {
	if !srv.requireAdmin(c) {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	if err := srv.store.DeleteTopic(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
func (srv *Server) DeleteAllTopics(c *gin.Context) {
	if !srv.requireAdmin(c) {
		return
	}
	if err := srv.store.DeleteAllTopics(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
