BINARY := squid-os
# Default install: user-local prefix (~/.local), no sudo. The machine
# installs to /usr/local only when explicitly asked:
#   make install PREFIX=/usr/local   (needs sudo, or a writable /usr/local/bin)
# DESTDIR is for packaging: logical PREFIX stays unchanged, files land
# under DESTDIR. Mirrors .squid-os/plans/distribution-installation/.
PREFIX ?= $(HOME)/.local
BINDIR := $(DESTDIR)$(PREFIX)/bin

.PHONY: build install uninstall clean

# Build always lands in ./squid-os — the single canonical build location.
# Nothing else writes a squid-os binary.
build:
	GIT_COMMIT=$(shell git rev-parse --short HEAD 2>/dev/null) && \
	CGO_ENABLED=0 go build -ldflags="-s -w -X squid-os/internal/version.GitCommit=$$GIT_COMMIT" -o $(BINARY) .

# Install: build, then atomically replace BINDIR/squid-os. Fails loudly
# if the destination is not writable — never silently falls back to a
# second location.
install: build
	mkdir -p $(BINDIR)
	rm -f $(BINDIR)/squid-os
	cp $(BINARY) $(BINDIR)/squid-os.tmp
	mv $(BINDIR)/squid-os.tmp $(BINDIR)/squid-os

uninstall:
	rm -f $(BINDIR)/squid-os

clean:
	rm -f $(BINARY)
