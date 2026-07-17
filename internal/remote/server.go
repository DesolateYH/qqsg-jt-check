package remote

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"qqsg-jt-check/internal/napcat"
)

// Server is the remote query server.
type Server struct {
	store  *Store
	port   string
	apiKey string
	napcat *napcat.Client
}

// NewServer creates a Server backed by the given data file path. napcatURL
// may be empty, which disables the /api/notify endpoint.
func NewServer(dataPath, port, apiKey, napcatURL, napcatToken string) *Server {
	s := &Server{
		store:  NewStore(dataPath),
		port:   port,
		apiKey: apiKey,
	}
	if strings.TrimSpace(napcatURL) != "" {
		s.napcat = napcat.New(strings.TrimSpace(napcatURL), strings.TrimSpace(napcatToken), 10*time.Second)
	}
	return s
}

// Run loads persisted data and starts the HTTP server.
func (s *Server) Run() error {
	if err := s.store.Load(); err != nil {
		return err
	}

	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.Recovery())

	// CORS middleware
	router.Use(func(c *gin.Context) {
		c.Writer.Header().Set("Access-Control-Allow-Origin", "*")
		c.Writer.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		c.Writer.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,DELETE,OPTIONS")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	})

	api := router.Group("/api")
	{
		api.POST("/push", s.handlePush)
		api.POST("/notify", s.handleNotify)
		api.GET("/people", s.handleListPeople)
		api.GET("/people/:name", s.handlePersonDetail)
		api.GET("/search", s.handleSearch)
		api.GET("/health", s.handleHealth)
	}

	return router.Run(":" + s.port)
}
