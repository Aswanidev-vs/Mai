# Mai - Offline AI Assistant Makefile
# Requires: Go 1.25+, GCC (for CGo), Git

.PHONY: help build run companion companion-open companion-virtual companion-native native native-test stop stop-overlay kill kill-overlay clean test vet fmt deps update-models

# Optional native renderer flags. On hybrid-GPU laptops where the discrete
# device cannot present to the display (e.g. NVIDIA Optimus), pass the GPU index
# that drives the panel: make companion-native NATIVE_GPU=0
NATIVE_GPU ?=
NATIVE_FLAGS ?=
WS_TOKEN ?=

# Default target
help:
	@echo "Mai - Offline AI Assistant Build System"
	@echo ""
	@echo "Available targets:"
	@echo "  build          - Build the main executable"
	@echo "  run            - Build and run the assistant"
	@echo "  companion      - Build and run with companion Web UI (port 8080)"
	@echo "  companion-open - Same as companion, opens browser on start"
	@echo "  companion-virtual - Transparent desktop overlay showing the VRM on top of other apps"
	@echo "  companion-native  - Native Vulkan companion driven by the companion server (opt-in)"
	@echo "  native         - Build and run the native Vulkan companion prototype"
	@echo "  native-test    - Offscreen render of the native prototype (writes native/frame.png)"
	@echo "  stop           - Stop the overlay and the companion server"
	@echo "  stop-overlay   - Stop only the transparent overlay"
	@echo "  clean          - Clean build artifacts"
	@echo "  test           - Run tests"
	@echo "  vet            - Run go vet"
	@echo "  fmt            - Format code"
	@echo "  deps           - Download dependencies"
	@echo "  update-models  - Update model checksums"
	@echo "  setup          - Initial project setup"
	@echo ""

# Detect OS for browser open command
UNAME := $(shell uname -s)
ifeq ($(UNAME),Linux)
  OPEN_CMD := xdg-open
else ifeq ($(UNAME),Darwin)
  OPEN_CMD := open
else
  # Windows (Git Bash / MSYS2)
  OPEN_CMD := cmd.exe /c start
endif

# Build the main executable
build:
	@echo "Building Mai..."
	go build -o mai.exe ./cmd/mai
	@echo "Build complete: mai.exe"

# Build and run
run: build
	@echo "Starting Mai..."
	./mai.exe

# Build and run with companion Web UI enabled
companion: build
	@echo "Starting Mai with Companion UI at http://localhost:8080..."
	./mai.exe --companion

# Build, run, and open browser
companion-open: build
	@echo "Starting Mai with Companion UI..."
	./mai.exe --companion &
	@echo "Waiting for server..."
	@for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do \
		if curl -s -o /dev/null -w "%{http_code}" http://localhost:8080/api/health 2>/dev/null | grep -q "200"; then \
			echo "Server ready!"; \
			break; \
		fi; \
		sleep 1; \
	done
	$(OPEN_CMD) http://localhost:8080
	@echo "Press Ctrl+C to stop"

# Build and run the transparent desktop overlay (Windows only)
companion-virtual: build
	@echo "Building the transparent overlay..."
	go build -o transparent.exe ./transparent
	@echo "Starting Mai with the companion server..."
	./mai.exe --companion &
	@echo "Waiting for server..."
	@for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do \
		if curl -s -o /dev/null -w "%{http_code}" http://localhost:8080/api/health 2>/dev/null | grep -q "200"; then \
			echo "Server ready!"; \
			break; \
		fi; \
		sleep 1; \
	done
	@echo "Starting the transparent overlay..."
	./transparent.exe --url http://localhost:8080/virtual/
	@echo "Press Ctrl+C to stop"

# Build and run the native Vulkan companion against the companion server.
# Opt-in during migration: companion-virtual (WebView2) stays the default until
# the native renderer passes the full live AI/ASR/TTS acceptance run.
companion-native: build
	@echo "Building the native Vulkan companion..."
	cd native && go build -o ../native.exe .
	@echo "Starting Mai with the companion server..."
	./mai.exe --companion &
	@echo "Waiting for server..."
	@for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do \
		if curl -s -o /dev/null -w "%{http_code}" http://localhost:8080/api/health 2>/dev/null | grep -q "200"; then \
			echo "Server ready!"; \
			break; \
		fi; \
		sleep 1; \
	done
	@echo "Starting the native companion renderer..."
	./native.exe -overlay -physics -windows \
		-vrm internal/server/static/assets/mai.vrm \
		-vrma internal/server/static/assets/idle_loop.vrma \
		-walk internal/server/static/assets/walk-front.vrma \
		-ws ws://127.0.0.1:8080/ws \
		$(if $(WS_TOKEN),-token $(WS_TOKEN)) \
		$(if $(NATIVE_GPU),-gpu $(NATIVE_GPU)) $(NATIVE_FLAGS)
	@echo "Press Ctrl+C to stop"

# Build and run the native Vulkan companion prototype (Windows only).
# Separate Go module: the Vulkan binding is vendored and patched for Windows.
native:
	cd native && go run .

# Headless proof that the Vulkan pipeline works: renders one frame offscreen
# and writes it to native/frame.png (no window, no display needed).
native-test:
	cd native && go run . -offscreen 640x480 -out frame.png
	@echo "Wrote native/frame.png"

# Stop only the overlay, leaving the companion server running. This covers both
# the WebView2 host (transparent.exe) and the native renderer (native.exe).
# Git Bash/MSYS: the doubled slashes are deliberate; MSYS turns //IM into /IM.
stop-overlay:
	@echo "Stopping the desktop overlay..."
	@taskkill //IM transparent.exe //T >/dev/null 2>&1 || true
	@taskkill //IM native.exe //T >/dev/null 2>&1 || true
	@sleep 1
	@taskkill //IM transparent.exe //T //F >/dev/null 2>&1 || true
	@taskkill //IM native.exe //T //F >/dev/null 2>&1 || true
	@echo "Overlay stopped."

# Stop the overlay first, then the companion server. Killing the server first
# leaves the overlay open on WebView2's "localhost refused to connect" page.
stop: stop-overlay
	@echo "Stopping the companion server..."
	@taskkill //IM mai.exe //T //F >/dev/null 2>&1 || true
	@echo "Mai stopped."

# Friendly aliases.
kill-overlay: stop-overlay
kill: stop

# Clean build artifacts
clean:
	@echo "Cleaning build artifacts..."
	go clean ./...
	rm -f mai.exe
	rm -f transparent.exe
	rm -f native.exe
	rm -rf data/cache/*
	@echo "Clean complete"

# Run tests
test:
	@echo "Running tests..."
	go test ./...

# Run go vet
vet:
	@echo "Running go vet..."
	go vet ./internal/... ./pkg/...

# Format code
fmt:
	@echo "Formatting code..."
	go fmt ./...

# Download dependencies
deps:
	@echo "Downloading dependencies..."
	go mod download
	go mod tidy

# Update model checksums (placeholder)
update-models:
	@echo "Updating model checksums..."
	@echo "Note: Model files are not version-controlled."
	@echo "Update sherpa-onnx model directories manually."

# Initial project setup
setup: deps
	@echo "Setting up Mai project..."
	@echo ""
	@echo "Next steps:"
	@echo "1. Copy config.example.yaml to config.yaml"
	@echo "2. Download required models from https://github.com/k2-fsa/sherpa-onnx/releases"
	@echo "3. Update model paths in config.yaml"
	@echo "4. Install Ollama: https://ollama.ai/download"
	@echo "5. Run 'ollama pull gemma3:4b' (or your preferred model)"
	@echo "6. Run 'make build' to compile"
	@echo "7. Run 'make run' to start"