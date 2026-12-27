# Builds the workload generators used by every kit. Needs only a C compiler.
CC      ?= gcc
CFLAGS  ?= -O2 -g -Wall -Wextra
BIN     := bin
PROGS   := calib latprobe batchburn llmhost upffwd upfload

all: $(addprefix $(BIN)/,$(PROGS))

$(BIN)/%: src/%.c src/bench.h src/upf.h
	@mkdir -p $(BIN)
	$(CC) $(CFLAGS) -o $@ $< -lpthread

clean:
	rm -rf $(BIN)

.PHONY: all clean
