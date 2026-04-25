package remote

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// Server is the remote query server.
type Server struct {
	store  *Store
	port   string
	apiKey string
}

// NewServer creates a Server backed by the given data file path.
func NewServer(dataPath, port, apiKey string) *Server {
	return &Server{
		store:  NewStore(dataPath),
		port:   port,
		apiKey: apiKey,
	}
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
		api.GET("/people", s.handleListPeople)
		api.GET("/people/:name", s.handlePersonDetail)
		api.GET("/search", s.handleSearch)
		api.GET("/health", s.handleHealth)
	}

	return router.Run(":" + s.port)
}
