package main

import (
	"embed"
	"log"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
)

//go:embed static/index.html
var staticFiles embed.FS

func main() {
	store, err := InitStore()
	if err != nil {
		log.Fatalf("Database init failed: %v", err)
	}

	srv := NewServer(store)
	r := gin.Default()

	// Эндпоинт для авто-пинга (GET и HEAD — для cron-job.org и UptimeRobot)
	r.GET("/health", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})
	r.HEAD("/health", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	r.GET("/", func(c *gin.Context) {
		data, err := staticFiles.ReadFile("static/index.html")
		if err != nil {
			c.String(http.StatusInternalServerError, "UI not found")
			return
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", data)
	})

	api := r.Group("/api")
	{
		api.GET("/state", srv.GetState)
		api.POST("/deck/draw", srv.DrawCard)
		api.POST("/deck/shuffle", srv.ShuffleOrder)
		api.POST("/deck/reset", srv.ResetDeck)
		api.POST("/topics/:id/undraw", srv.UndrawTopic)
		api.PUT("/settings", srv.SaveSettings)

		// Админ-маршруты для преподавателя
		api.POST("/admin/verify", srv.VerifyPIN)
		api.POST("/topics", srv.CreateTopic)
		api.PUT("/topics/:id", srv.UpdateTopic)
		api.DELETE("/topics/:id", srv.DeleteTopic)
		api.DELETE("/topics", srv.DeleteAllTopics)
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Printf("Speaking Deck running on http://localhost:%s (DB: %s)", port, store.driver)
	if err := r.Run(":" + port); err != nil {
		log.Fatal(err)
	}
}
