# Builds the workload generators. The default target needs only a C compiler.
# kvstore needs librocksdb-dev and frameenc needs libx264-dev; their kits build them.
CC      ?= gcc
CFLAGS  ?= -O2 -g -Wall -Wextra
BIN     := bin
PROGS   := calib latprobe batchburn llmhost upffwd upfload gameserver

LDLIBS_kvstore := -lrocksdb
LDLIBS_frameenc := -lx264

all: $(addprefix $(BIN)/,$(PROGS))

$(BIN)/%: src/%.c src/bench.h src/upf.h src/bg.h
	@mkdir -p $(BIN)
	$(CC) $(CFLAGS) -o $@ $< -lpthread $(LDLIBS_$*)

clean:
	rm -rf $(BIN)

.PHONY: all clean
