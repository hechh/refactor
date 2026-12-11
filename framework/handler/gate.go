package handler

import "github.com/gin-gonic/gin"

// admissionGate aborts the chain before any module stage when the proof is absent.
func admissionGate(cfg Config, admits func(*gin.Context) bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !admits(c) {
			Reject(c, cfg.ErrorMapper, cfg.Responder, ErrAdmission)
		}
	}
}

func gateFor(cfg Config, level Level) func(*gin.Context) bool {
	switch level {
	case _PROTECTED:
		return cfg.ProtectedGate
	case _SESSION_ONLY:
		return cfg.SessionGate
	default:
		return nil
	}
}
