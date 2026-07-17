package project

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type ProjectType string

const (
	TypeNodeJS   ProjectType = "nodejs"
	TypePython   ProjectType = "python"
	TypeJava     ProjectType = "java"
	TypeGo       ProjectType = "go"
	TypeDocker   ProjectType = "docker"
	TypeCompose  ProjectType = "compose"
	TypeStatic   ProjectType = "static"
	TypeUnknown  ProjectType = "unknown"
)

type ScanResult struct {
	Type           ProjectType
	RuntimeVersion string
	EntryPoint     string
	BuildCmd       string
	StartCmd       string
	Port           int
	Confidence     float64
}

func Scan(projectPath string) (*ScanResult, error) {
	if _, err := os.Stat(projectPath); os.IsNotExist(err) {
		return nil, fmt.Errorf("project path not found: %s", projectPath)
	}

	results := []*ScanResult{}

	if r := scanDocker(projectPath); r != nil {
		results = append(results, r)
	}
	if r := scanNodeJS(projectPath); r != nil {
		results = append(results, r)
	}
	if r := scanPython(projectPath); r != nil {
		results = append(results, r)
	}
	if r := scanJava(projectPath); r != nil {
		results = append(results, r)
	}
	if r := scanGo(projectPath); r != nil {
		results = append(results, r)
	}
	if r := scanStatic(projectPath); r != nil {
		results = append(results, r)
	}

	if len(results) == 0 {
		return &ScanResult{Type: TypeUnknown, Confidence: 0}, nil
	}

	best := results[0]
	for _, r := range results[1:] {
		if r.Confidence > best.Confidence {
			best = r
		}
	}

	return best, nil
}

func scanDocker(path string) *ScanResult {
	if fileExists(path, "Dockerfile") {
		return &ScanResult{
			Type:           TypeDocker,
			Confidence:     0.95,
			BuildCmd:       "nerdctl build -t {{name}} .",
			StartCmd:       "nerdctl run -d --name {{name}} {{name}}",
			Port:           8080,
			RuntimeVersion: "latest",
		}
	}
	if fileExists(path, "docker-compose.yml") || fileExists(path, "compose.yml") {
		return &ScanResult{
			Type:           TypeCompose,
			Confidence:     0.95,
			BuildCmd:       "",
			StartCmd:       "nerdctl compose up -d",
			Port:           8080,
			RuntimeVersion: "latest",
		}
	}
	return nil
}

func scanNodeJS(path string) *ScanResult {
	pkgPath := filepath.Join(path, "package.json")
	data, err := os.ReadFile(pkgPath)
	if err != nil {
		return nil
	}

	content := string(data)

	startCmd := "node index.js"
	port := 3000

	if strings.Contains(content, `"start"`) {
		startCmd = "npm start"
	}
	if strings.Contains(content, `"dev"`) {
		startCmd = "npm start"
	}
	if strings.Contains(content, "next") {
		startCmd = "npm start"
		port = 3000
	}
	if strings.Contains(content, "express") {
		port = 3000
	}
	if strings.Contains(content, "koa") {
		port = 3000
	}
	if strings.Contains(content, "nest") {
		startCmd = "npm run start:prod"
		port = 3000
	}

	version := "20"
	if strings.Contains(content, `"engines"`) {
		version = "20"
	}

	return &ScanResult{
		Type:           TypeNodeJS,
		RuntimeVersion: version,
		EntryPoint:     pkgPath,
		BuildCmd:       "npm ci --production",
		StartCmd:       startCmd,
		Port:           port,
		Confidence:     0.9,
	}
}

func scanPython(path string) *ScanResult {
	if !fileExists(path, "requirements.txt") && !fileExists(path, "pyproject.toml") {
		return nil
	}

	startCmd := "gunicorn app:app"
	port := 8000

	if fileExists(path, "main.py") {
		startCmd = "python main.py"
	}
	if fileExists(path, "app.py") {
		startCmd = "gunicorn app:app"
	}
	if fileExists(path, "manage.py") {
		startCmd = "gunicorn mysite.wsgi:application"
	}

	version := "3.12"

	return &ScanResult{
		Type:           TypePython,
		RuntimeVersion: version,
		EntryPoint:     filepath.Join(path, "requirements.txt"),
		BuildCmd:       "pip install -r requirements.txt",
		StartCmd:       startCmd,
		Port:           port,
		Confidence:     0.85,
	}
}

func scanJava(path string) *ScanResult {
	if fileExists(path, "pom.xml") {
		return &ScanResult{
			Type:           TypeJava,
			RuntimeVersion: "21",
			EntryPoint:     filepath.Join(path, "pom.xml"),
			BuildCmd:       "mvn package -DskipTests",
			StartCmd:       "java -jar target/*.jar",
			Port:           8080,
			Confidence:     0.85,
		}
	}
	if fileExists(path, "build.gradle") || fileExists(path, "build.gradle.kts") {
		return &ScanResult{
			Type:           TypeJava,
			RuntimeVersion: "21",
			EntryPoint:     filepath.Join(path, "build.gradle"),
			BuildCmd:       "gradle build -x test",
			StartCmd:       "java -jar build/libs/*.jar",
			Port:           8080,
			Confidence:     0.85,
		}
	}
	return nil
}

func scanGo(path string) *ScanResult {
	if !fileExists(path, "go.mod") {
		return nil
	}

	return &ScanResult{
		Type:           TypeGo,
		RuntimeVersion: "1.23",
		EntryPoint:     filepath.Join(path, "go.mod"),
		BuildCmd:       "go build -o app",
		StartCmd:       "./app",
		Port:           8080,
		Confidence:     0.85,
	}
}

func scanStatic(path string) *ScanResult {
	if !fileExists(path, "index.html") {
		return nil
	}

	if fileExists(path, "package.json") || fileExists(path, "requirements.txt") ||
		fileExists(path, "go.mod") || fileExists(path, "pom.xml") {
		return nil
	}

	return &ScanResult{
		Type:           TypeStatic,
		RuntimeVersion: "latest",
		EntryPoint:     filepath.Join(path, "index.html"),
		BuildCmd:       "",
		StartCmd:       "nginx -g 'daemon off;'",
		Port:           80,
		Confidence:     0.7,
	}
}

func fileExists(path, name string) bool {
	_, err := os.Stat(filepath.Join(path, name))
	return err == nil
}

func GenerateDockerfile(result *ScanResult, port int) string {
	switch result.Type {
	case TypeNodeJS:
		return fmt.Sprintf(`FROM node:%s-alpine
WORKDIR /app
COPY package*.json ./
RUN npm ci --production
COPY . .
EXPOSE %d
CMD ["npm", "start"]`, result.RuntimeVersion, port)

	case TypePython:
		return fmt.Sprintf(`FROM python:%s-slim
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt gunicorn
COPY . .
EXPOSE %d
CMD ["gunicorn", "--bind", "0.0.0.0:%d", "app:app"]`, result.RuntimeVersion, port, port)

	case TypeGo:
		return fmt.Sprintf(`FROM golang:%s-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o app
FROM alpine:latest
WORKDIR /app
COPY --from=builder /app/app .
EXPOSE %d
CMD ["./app"]`, result.RuntimeVersion, port)

	case TypeJava:
		// scanJava distinguishes the build tool via BuildCmd; probing the
		// filesystem here would check the server process's working directory.
		if strings.HasPrefix(result.BuildCmd, "gradle") {
			return fmt.Sprintf(`FROM gradle:%s-jdk AS builder
WORKDIR /app
COPY build.gradle .
RUN gradle dependencies --no-daemon
COPY . .
RUN gradle build -x test --no-daemon
FROM eclipse-temurin:%s-jre
WORKDIR /app
COPY --from=builder /app/build/libs/*.jar app.jar
EXPOSE %d
CMD ["java", "-jar", "app.jar"]`, result.RuntimeVersion, result.RuntimeVersion, port)
		}
		return fmt.Sprintf(`FROM maven:%s-eclipse-temurin AS builder
WORKDIR /app
COPY pom.xml .
RUN mvn dependency:go-offline
COPY . .
RUN mvn package -DskipTests
FROM eclipse-temurin:%s-jre
WORKDIR /app
COPY --from=builder /app/target/*.jar app.jar
EXPOSE %d
CMD ["java", "-jar", "app.jar"]`, result.RuntimeVersion, result.RuntimeVersion, port)

	case TypeStatic:
		return fmt.Sprintf(`FROM nginx:alpine
COPY . /usr/share/nginx/html
EXPOSE %d
CMD ["nginx", "-g", "daemon off;"]`, port)

	default:
		return ""
	}
}