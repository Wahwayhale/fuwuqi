package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/homeserv/homeserv/internal/project"
)

func (s *Server) uploadProject(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxUploadBytes+(1<<20))
	file, err := c.FormFile("file")
	if err != nil {
		fail(c, http.StatusBadRequest, "no file uploaded")
		return
	}
	if file.Size > maxUploadBytes {
		fail(c, http.StatusRequestEntityTooLarge, "archive exceeds 256 MB limit")
		return
	}
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}

	filename := filepath.Base(file.Filename)
	lowerName := strings.ToLower(filename)
	if !strings.HasSuffix(lowerName, ".zip") && !strings.HasSuffix(lowerName, ".tar.gz") &&
		!strings.HasSuffix(lowerName, ".tgz") && !strings.HasSuffix(lowerName, ".tar") {
		fail(c, http.StatusBadRequest, "unsupported file format, use .zip or .tar.gz")
		return
	}

	uploadDir := filepath.Join(s.dataDir, "projects", "uploads", generateID())
	projectDir := filepath.Join(uploadDir, "project")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		fail(c, http.StatusInternalServerError, "create upload directory failed")
		return
	}
	archivePath := filepath.Join(uploadDir, "source"+filepath.Ext(lowerName))
	if strings.HasSuffix(lowerName, ".tar.gz") {
		archivePath = filepath.Join(uploadDir, "source.tar.gz")
	}
	if err := c.SaveUploadedFile(file, archivePath); err != nil {
		os.RemoveAll(uploadDir)
		fail(c, http.StatusInternalServerError, "save file failed")
		return
	}
	defer os.Remove(archivePath)

	if err := extractArchive(archivePath, projectDir); err != nil {
		os.RemoveAll(uploadDir)
		fail(c, http.StatusBadRequest, "extract file failed: "+err.Error())
		return
	}
	projectDir = detectProjectRoot(projectDir)

	result, err := project.Scan(projectDir)
	if err != nil {
		fail(c, http.StatusInternalServerError, "scan project failed: "+err.Error())
		return
	}

	ok(c, gin.H{
		"project_dir": projectDir,
		"type":        string(result.Type),
		"version":     result.RuntimeVersion,
		"port":        result.Port,
		"confidence":  result.Confidence,
	})
}

func (s *Server) gitImport(c *gin.Context) {
	var req struct {
		URL    string `json:"url" binding:"required"`
		Branch string `json:"branch"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	if req.Branch == "" {
		req.Branch = "main"
	}
	if err := validateGitURL(req.URL); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateGitBranch(req.Branch); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	projectDir := fmt.Sprintf("/var/lib/homeserv/projects/%s", generateID())
	_, err := s.wsl.RunArgsWithTimeout(5*time.Minute, "git", "clone", "--branch", req.Branch, "--single-branch", "--", req.URL, projectDir)
	if err != nil {
		fail(c, http.StatusInternalServerError, "git clone failed: "+err.Error())
		return
	}

	result, err := project.Scan(fmt.Sprintf(`\\wsl$\HomeServ%s`, projectDir))
	if err != nil {
		result = &project.ScanResult{Type: project.TypeUnknown}
	}

	ok(c, gin.H{
		"project_dir": projectDir,
		"type":        string(result.Type),
		"version":     result.RuntimeVersion,
		"port":        result.Port,
	})
}

func (s *Server) scanProject(c *gin.Context) {
	var req struct {
		Path string `json:"path" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	result, err := project.Scan(req.Path)
	if err != nil {
		fail(c, http.StatusInternalServerError, "scan failed: "+err.Error())
		return
	}

	ok(c, result)
}
