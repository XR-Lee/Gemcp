package httpapi

import "github.com/gin-gonic/gin"

func writeError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}

func writeData(c *gin.Context, status int, data any, err error, onError func(*gin.Context, error)) {
	if err != nil {
		onError(c, err)
		return
	}
	c.JSON(status, gin.H{"data": data})
}
