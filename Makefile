# spark — Go CLI + Rust spark-core helper.
#   make build     build both binaries into ./ (spark, spark-core)
#   make install   copy both to ~/.local/bin
#   make test      go test + cargo test
#   make dist      release tarball + sha256 in ./dist
#   make clean     remove build artifacts

GO      ?= go
CARGO   ?= cargo
PREFIX  ?= $(HOME)/.local/bin
VERSION ?= 0.1.0
RUSTBIN := crates/spark-core/target/release/spark-core

.PHONY: build install test dist clean

build: spark spark-core

spark: $(shell find . -name '*.go' -not -path './crates/*')
	$(GO) build -trimpath -o spark .

spark-core: $(RUSTBIN)
	cp $(RUSTBIN) ./spark-core

$(RUSTBIN): crates/spark-core/src/main.rs crates/spark-core/Cargo.toml
	cd crates/spark-core && $(CARGO) build --release

install: build
	install -m 0755 spark spark-core $(PREFIX)/
	@echo "installed to $(PREFIX) — make sure it's on your PATH"

test:
	$(GO) vet ./...
	$(GO) test ./...
	cd crates/spark-core && $(CARGO) test

dist: build
	@name="spark-$(VERSION)-$$($(GO) env GOOS)-$$($(GO) env GOARCH)"; \
	rm -rf "dist/$$name" "dist/$$name.tar.gz" "dist/$$name.tar.gz.sha256"; \
	mkdir -p "dist/$$name"; \
	cp spark spark-core README.md LICENSE CHANGELOG.md install.sh "dist/$$name/"; \
	tar -czf "dist/$$name.tar.gz" -C dist "$$name"; \
	(cd dist && sha256sum "$$name.tar.gz" > "$$name.tar.gz.sha256"); \
	echo "built dist/$$name.tar.gz (+ .sha256)"

clean:
	rm -f spark spark-core
	rm -rf dist
	cd crates/spark-core && $(CARGO) clean
