# Gthulhu Scheduler Makefile
# 
# Usage:
#   make build              # Build for default architecture (x86_64)
#   make build ARCH=arm64   # Build for ARM64 architecture
#   make build-arm64        # Convenience target for ARM64 build
#   make test               # Test on x86_64
#   make test-arm64         # Test on ARM64
#   make image              # Build Docker image for x86_64
#   make image-arm64        # Build Docker image for ARM64
#

# Minimum required clang version
MIN_CLANG_VERSION = 17

# Auto-detect clang or use CLANG environment variable
CLANG ?= $(shell which clang 2>/dev/null)
ifeq ($(CLANG),)
    $(error clang not found. Please install clang $(MIN_CLANG_VERSION)+ or set CLANG environment variable)
endif

# Extract clang version
CLANG_VERSION := $(shell $(CLANG) --version | head -n1 | sed -E 's/.*version ([0-9]+).*/\1/')

# Validate clang version
ifeq ($(shell test $(CLANG_VERSION) -ge $(MIN_CLANG_VERSION); echo $$?),1)
    $(error clang version $(CLANG_VERSION) is too old. Minimum required: $(MIN_CLANG_VERSION))
endif

# Auto-detect clang resource directory for include paths
CLANG_RESOURCE_DIR := $(shell $(CLANG) --print-resource-dir)

$(info Using clang version $(CLANG_VERSION) at $(CLANG))
$(info Clang resource directory: $(CLANG_RESOURCE_DIR))

# Architecture configuration (default: x86_64, can override with ARCH=arm64)
ARCH ?= x86_64

# Detect host architecture for determining native vs cross-compilation
HOST_ARCH := $(shell uname -m)

# Architecture-specific settings
ifeq ($(ARCH),arm64)
    ARCH_DEFINE = -D__TARGET_ARCH_arm64
    GOARCH_ENV = CGO_ENABLED=1 GOARCH=arm64
    # Use native compilers if building natively on aarch64, otherwise use cross-compilation tools
    ifeq ($(HOST_ARCH),aarch64)
        CGO_CC = gcc
        LIBBPF_CC = gcc
    else
        CGO_CC = aarch64-linux-gnu-gcc
        LIBBPF_CC = aarch64-linux-gnu-gcc
    endif
else
    ARCH_DEFINE = -D__TARGET_ARCH_x86
    GOARCH_ENV = 
    CGO_CC = clang
    LIBBPF_CC = gcc
endif

# Detect sudo availability (empty in Docker/root environments)
SUDO := $(shell command -v sudo 2>/dev/null)

OUTPUT = output
LIBBPF_SRC = $(abspath libbpf/src)
LIBBPF_OBJ = $(abspath $(OUTPUT)/libbpf.a)
LIBBPF_OBJDIR = $(abspath ./$(OUTPUT)/libbpf)
LIBBPF_DESTDIR = $(abspath ./$(OUTPUT))


# qumun's BPF scheduler is written in Go (qumun/ebpf/main.go) and built with tinybpf, which qumun/ebpf/go.mod pins
# and which runs TinyGo and LLVM's llvm-link, opt, and llc (LLVM_DIR, by default LLVM 22's).
BPF_OBJ = qumun/ebpf/main.bpf.o
BPF_SRC = $(addprefix qumun/ebpf/,main.go cgroup.go go.mod go.sum tinybpf.json)
LLVM_DIR ?= $(firstword $(wildcard /usr/lib/llvm-22/bin /usr/lib/llvm-23/bin /usr/local/opt/llvm/bin))
TINYGO ?= tinygo
TINYBPF_FLAGS = --tinygo "$(shell command -v $(TINYGO))"

# Monitor BPF target
MONITOR_BPF_SRC = monitor/bpf/sched_monitor.bpf.c
MONITOR_BPF_OBJ = sched_monitor.bpf.o
MONITOR_BPF_DIR = monitor/bpf

BASEDIR = $(abspath .)
LIBBPF_INCLUDE_UAPI = $(abspath ./libbpf/include/uapi)
CGOFLAG = $(GOARCH_ENV) CC=$(CGO_CC) CGO_CFLAGS="-I$(BASEDIR) -I$(BASEDIR)/qumun -I$(BASEDIR)/$(OUTPUT)" CGO_LDFLAGS="-lelf -lz $(LIBBPF_OBJ) -lzstd $(BASEDIR)/libwrapper.a"
STATIC=

# Version stamped into the binaries. Image builds pass it in; see RELEASING.md.
# Without Git history, such as in a source tarball, it is "dev".
override GTHULHU_VERSION := $(or $(GTHULHU_VERSION),$(shell git describe --tags --always 2>/dev/null | sed 's/^v//'),dev)

.PHONY: build
build: clean $(BPF_OBJ) libbpf libbpf-uapi wrapper monitor-bpf
	# Cgo does not track changes to the external wrapper archive and skeleton.
	$(CGOFLAG) go build -a -ldflags "-w -s -checklinkname=0 -X github.com/Gthulhu/api/pkg/version.Version=$(GTHULHU_VERSION)" main.go

# Build monitor eBPF object (sched_monitor.bpf.o)
.PHONY: monitor-bpf
monitor-bpf: $(MONITOR_BPF_OBJ)

$(MONITOR_BPF_OBJ): $(MONITOR_BPF_SRC) $(MONITOR_BPF_DIR)/sched_monitor.h
	@echo "==> Generating vmlinux.h for monitor BPF"
	bpftool/src/bpftool btf dump file /sys/kernel/btf/vmlinux format c > $(MONITOR_BPF_DIR)/vmlinux.h
	@echo "==> Compiling monitor BPF: $@"
	$(CLANG) -g -O2 -target bpf \
		$(ARCH_DEFINE) \
		-I $(MONITOR_BPF_DIR) \
		-c $(MONITOR_BPF_SRC) -o $@

# Build for ARM64 architecture
.PHONY: build-arm64
build-arm64:
	$(MAKE) build ARCH=arm64

# Build for x86_64 architecture (explicit)
.PHONY: build-x86_64
build-x86_64:
	$(MAKE) build ARCH=x86_64

.PHONY: lint
lint: build
	$(CGOFLAG) go vet -ldflags "-w -s $(STATIC)" main.go
	$(CGOFLAG) go vet -ldflags "-w -s $(STATIC)" ./internal/...
	$(CGOFLAG) go vet -ldflags "-w -s $(STATIC)" ./util/...
	$(CGOFLAG) go vet -ldflags "-w -s $(STATIC)" ./monitor/...

.PHONY: test-monitor
test-monitor:
	$(CGOFLAG) go test -v -count=1 ./monitor/...

# Build the gthulhu-cli tool (pure Go, no BPF dependencies)
.PHONY: cli
cli:
	cd cli && go build -ldflags "-w -s -X github.com/Gthulhu/Gthulhu/cli/cmd.version=$(GTHULHU_VERSION)" -o ../gthulhu-cli .

.PHONY: cli-test
cli-test:
	cd cli && go test ./...

image: build
	docker build -t 127.0.0.1:32000/gthulhu:latest .

# Build ARM64 Docker image
.PHONY: image-arm64
image-arm64:
	$(MAKE) build-arm64
	docker build -t 127.0.0.1:32000/gthulhu:latest-arm64 .

# Default kernel version for testing
KERNEL_VERSION ?= 6.12

# Schtest configuration
SCHTEST_REPO = https://github.com/sched-ext/schtest.git
SCHTEST_DIR = schtest

test: build
	@echo "Running scheduler test for $(KERNEL_VERSION)..."
	@chmod +x scripts/test_scheduler.sh
	@vng --verbose -r v$(KERNEL_VERSION) -- bash scripts/test_scheduler.sh || \
		(echo "Retrying scheduler test (attempt 2 of 2)..." && vng --verbose -r v$(KERNEL_VERSION) -- bash scripts/test_scheduler.sh)

# Test with ARM64 build
.PHONY: test-arm64
test-arm64:
	$(MAKE) build-arm64
	@echo "Running ARM64 scheduler test for $(KERNEL_VERSION)..."
	@chmod +x scripts/test_scheduler.sh
	@vng --verbose --arch arm64 -r v$(KERNEL_VERSION) -- bash scripts/test_scheduler.sh || \
		(echo "Retrying ARM64 scheduler test (attempt 2 of 2)..." && vng --verbose --arch arm64 -r v$(KERNEL_VERSION) -- bash scripts/test_scheduler.sh)

# Schtest targets
.PHONY: schtest-dep
schtest-dep:
	@if [ ! -d "$(SCHTEST_DIR)" ]; then \
		echo "Cloning schtest repository..."; \
		git clone $(SCHTEST_REPO) $(SCHTEST_DIR); \
	fi
	@if [ -d "$(SCHTEST_DIR)" ]; then \
		cd $(SCHTEST_DIR) && git pull || true; \
	fi

.PHONY: schtest-build
schtest-build: schtest-dep
	@if [ -d "$(SCHTEST_DIR)" ]; then \
		echo "Building schtest..."; \
		cd $(SCHTEST_DIR) && \
		if [ -f "Cargo.toml" ]; then \
			echo "Building schtest debug version..."; \
			cargo build || echo "Warning: schtest debug build failed, continuing..."; \
			echo "Building schtest release version..."; \
			cargo build --release || echo "Warning: schtest release build failed, continuing..."; \
		elif [ -f "Makefile" ]; then \
			$(MAKE) || echo "Warning: schtest build failed, continuing..."; \
		elif [ -f "meson.build" ]; then \
			meson setup build --prefix ~ || echo "Warning: schtest meson setup failed, continuing..."; \
			meson compile -C build || echo "Warning: schtest meson compile failed, continuing..."; \
		fi; \
	fi

.PHONY: schtest
schtest: build schtest-build
	@echo "Running schtest for $(KERNEL_VERSION)..."
	@chmod +x scripts/test_schtest.sh
	@vng --verbose -r v$(KERNEL_VERSION) -- bash scripts/test_schtest.sh || \
		(echo "Retrying schtest (attempt 2 of 2)..." && vng --verbose -r v$(KERNEL_VERSION) -- bash scripts/test_schtest.sh)

.PHONY: libbpf-uapi
libbpf-uapi: $(LIBBPF_SRC)
	UAPIDIR=$(LIBBPF_DESTDIR) \
		$(MAKE) -C $(LIBBPF_SRC) install_uapi_headers

.PHONY: libbpf
libbpf: $(LIBBPF_SRC) $(wildcard $(LIBBPF_SRC)/*.[ch])
	$(MAKE) -C $(LIBBPF_SRC) clean
	CC="$(LIBBPF_CC)" CFLAGS="-g -O2 -Wall -fpie" \
	   $(MAKE) -C $(LIBBPF_SRC) \
		BUILD_STATIC_ONLY=1 \
		OBJDIR=$(LIBBPF_OBJDIR) \
		DESTDIR=$(LIBBPF_DESTDIR) \
		INCLUDEDIR= LIBDIR= UAPIDIR= install
	$(eval STATIC=-extldflags -static)

dep:
	git clone https://github.com/libbpf/libbpf.git && \
	cd libbpf && \
	git checkout 09b9e83 && \
	cd src && \
	make && \
	$(SUDO) make install
	git clone -b v7.6.0 --recursive https://github.com/libbpf/bpftool.git && \
	cd bpftool/src && make 


$(BPF_OBJ): $(BPF_SRC)
	cd qumun/ebpf && PATH="$(LLVM_DIR):$$PATH" go tool tinybpf build $(TINYBPF_FLAGS) .

.PHONY: bpf
bpf: $(BPF_OBJ)

.PHONY: wrapper
wrapper: $(BPF_OBJ)
	bpftool/src/bpftool gen skeleton $(BPF_OBJ) > qumun/main.skeleton.h
	$(CGO_CC) -g -O2 -Wall -fPIC -I ./ -c qumun/wrapper.c -o wrapper.o
	$(CGO_CC) -g -O2 -Wall -fPIC -c qumun/hotpath.c -o hotpath.o
	ar rcs libwrapper.a wrapper.o hotpath.o

clean:
	rm -f $(BPF_OBJ) || true
	rm -rf output || true
	rm libwrapper.a || true
	rm *.skeleton.h || true
	rm *.ll *.o || true
	rm main || true
	rm -f $(MONITOR_BPF_OBJ) || true
	rm -f $(MONITOR_BPF_DIR)/vmlinux.h || true