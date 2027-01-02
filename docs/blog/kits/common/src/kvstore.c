// SPDX-License-Identifier: Apache-2.0
// A service on RocksDB (the real library, through its C API): reader threads
// answer requests of --gets random lookups, a writer thread applies updates at
// a fixed rate, and RocksDB's own threads flush and compact behind them.
//
// Requests are open loop, as in latprobe.c: latency counts from the time a
// request was due. All files live in --db, which should be on tmpfs so that
// the CPU, not a disk, is what the threads compete for.
//   kvstore --prepare --db DIR     fill a database, then exit
//   kvstore --db DIR --ipu N ...   run against it (it is modified)
#include "bench.h"
#include <rocksdb/c.h>

static rocksdb_t *db;
static uint64_t start, nkeys, vsize;
static double warm, dur;

struct cli { pthread_t t; int id, ops; uint64_t interval, nwarm, nmeas, n, *lat; };

static void check(char *err)
{
	if (err) {
		fprintf(stderr, "rocksdb: %s\n", err);
		exit(1);
	}
}

static uint64_t rnd(uint64_t *s)
{
	*s ^= *s << 13, *s ^= *s >> 7, *s ^= *s << 17;
	return *s;
}

static void put(rocksdb_writeoptions_t *wo, uint64_t *s, uint64_t k)
{
	char key[32], *err = NULL, val[4096];

	snprintf(key, sizeof(key), "user%016llu", (unsigned long long)k);
	for (uint64_t i = 0; i < vsize; i += 8) { /* compresses to about half */
		uint64_t v = rnd(s) & 0xffffffff;
		memcpy(val + i, &v, 8);
	}
	rocksdb_put(db, wo, key, 20, val, vsize, &err);
	check(err);
}

static void *client(void *arg)
{
	struct cli *c = arg;
	int writer = c->id < 0;
	rocksdb_readoptions_t *ro = rocksdb_readoptions_create();
	rocksdb_writeoptions_t *wo = rocksdb_writeoptions_create();
	uint64_t s = 88172645463325252ULL + 977 * (c->id + 2);

	thread_setup(writer ? "kv-write" : "kv-read");
	for (uint64_t k = 0; k < c->nwarm + c->nmeas; k++) {
		uint64_t due = start + c->interval * (c->id + 1) / 7 + k * c->interval;

		if (mono_ns() < due)
			sleep_until(due);
		if (mono_ns() > start + (warm + dur + 5) * NSEC)
			break;
		for (int i = 0; i < c->ops; i++) {
			char key[32], *err = NULL;
			size_t len;

			if (writer) {
				put(wo, &s, rnd(&s) % nkeys);
				continue;
			}
			snprintf(key, sizeof(key), "user%016llu", (unsigned long long)(rnd(&s) % nkeys));
			free(rocksdb_get(db, ro, key, 20, &len, &err));
			check(err);
		}
		if (k >= c->nwarm)
			c->lat[c->n++] = mono_ns() - due;
	}
	return NULL;
}

static unsigned long long prop(const char *name)
{
	uint64_t v = 0;
	rocksdb_property_int(db, name, &v);
	return v;
}

int main(int argc, char **argv)
{
	int prepare = 0, nr = opt(argc, argv, "--readers", 2), jobs = opt(argc, argv, "--compactions", 2);
	const char *dir = NULL;
	char *err = NULL;
	struct cli *c;
	uint64_t *all, n = 0, nexp = 0;

	for (int i = 1; i < argc; i++) {
		prepare |= !strcmp(argv[i], "--prepare");
		if (!strcmp(argv[i], "--db") && i + 1 < argc)
			dir = argv[i + 1];
	}
	if (!dir) {
		fprintf(stderr, "usage: kvstore --db DIR [--prepare | --readers --interval-us --gets --writes-per-s ...]\n");
		return 2;
	}
	warm = opt(argc, argv, "--warmup", 10);
	dur = opt(argc, argv, "--duration", 60);
	nkeys = opt(argc, argv, "--keys", 60000);
	vsize = opt(argc, argv, "--value", 800);
	if (vsize > 4096 || vsize % 8)
		return 2;

	rocksdb_options_t *o = rocksdb_options_create();
	rocksdb_env_t *env = rocksdb_create_default_env();
	rocksdb_block_based_table_options_t *bt = rocksdb_block_based_options_create();

	rocksdb_env_set_background_threads(env, jobs);
	rocksdb_env_set_high_priority_background_threads(env, 1);
	rocksdb_options_set_env(o, env);
	rocksdb_options_set_create_if_missing(o, 1);
	rocksdb_options_set_max_background_jobs(o, jobs + 1);
	rocksdb_options_set_compression(o, rocksdb_zstd_compression);
	/* Small buffers and levels, so that a short run sees many compactions. */
	rocksdb_options_set_write_buffer_size(o, 1 << 20);
	rocksdb_options_set_target_file_size_base(o, 1 << 20);
	rocksdb_options_set_max_bytes_for_level_base(o, 4 << 20);
	rocksdb_block_based_options_set_block_cache(bt, rocksdb_cache_create_lru(256 << 20));
	rocksdb_block_based_options_set_filter_policy(bt, rocksdb_filterpolicy_create_bloom(10));
	rocksdb_options_set_block_based_table_factory(o, bt);
	db = rocksdb_open(o, dir, &err);
	check(err);
	if (prepare) {
		rocksdb_writeoptions_t *wo = rocksdb_writeoptions_create();
		uint64_t s = 1;

		rocksdb_writeoptions_disable_WAL(wo, 1);
		for (uint64_t k = 0; k < nkeys; k++)
			put(wo, &s, k * 7919 % nkeys);
		rocksdb_compact_range(db, NULL, 0, NULL, 0);
		rocksdb_flushoptions_t *fo = rocksdb_flushoptions_create();
		rocksdb_flush(db, fo, &err);
		check(err);
		rocksdb_close(db);
		return 0;
	}
	start = start_ns(argc, argv);
	c = xcalloc(nr + 1, sizeof(*c));
	for (int i = 0; i <= nr; i++) {
		int w = i == nr;

		c[i].id = w ? -1 : i;
		c[i].ops = w ? opt(argc, argv, "--puts", 10) : opt(argc, argv, "--gets", 10);
		c[i].interval = w ? 1e9 * c[i].ops / opt(argc, argv, "--writes-per-s", 2000)
				  : opt(argc, argv, "--interval-us", 10000) * 1e3;
		c[i].nwarm = warm * 1e9 / c[i].interval;
		c[i].nmeas = dur * 1e9 / c[i].interval;
		c[i].lat = xcalloc(c[i].nmeas, 8);
		if (pthread_create(&c[i].t, NULL, client, &c[i]))
			die("pthread_create");
	}
	for (int i = 0; i <= nr; i++)
		pthread_join(c[i].t, NULL);
	all = xcalloc(c[0].nmeas * nr, 8);
	for (int i = 0; i < nr; i++) {
		memcpy(all + n, c[i].lat, c[i].n * 8);
		n += c[i].n;
		nexp += c[i].nmeas;
	}
	printf("{\"expected\":%llu,\"completed\":%llu,\"writes_expected\":%llu,\"writes_completed\":%llu,"
	       "\"l0_files\":%d,\"pending_compaction_bytes\":%llu,", (unsigned long long)nexp, (unsigned long long)n,
	       (unsigned long long)c[nr].nmeas, (unsigned long long)c[nr].n,
	       atoi(rocksdb_property_value(db, "rocksdb.num-files-at-level0")),
	       prop("rocksdb.estimate-pending-compaction-bytes"));
	json_dist("get", all, n);
	printf(",");
	json_dist("put", c[nr].lat, c[nr].n);
	printf("}\n");
	fflush(stdout);
	_exit(0); /* closing would wait for the compactions */
}
