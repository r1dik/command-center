/* Stands in for NVIDIA's library on the test machine, which has no such card. */
#include <windows.h>
#include <stdlib.h>
#define API __declspec(dllexport) int

typedef struct { unsigned long long at; union { double d; unsigned int u; } v; } sample;
static unsigned long long now = 1000;

static unsigned int setting(const char *name) {
	char b[32] = "0";
	GetEnvironmentVariableA(name, b, sizeof b);
	return (unsigned int)atoi(b);
}

API nvmlInit_v2(void) { return 0; }
API nvmlDeviceGetHandleByIndex_v2(unsigned int i, void **d) { *d = &now; return i ? 2 : 0; }
API nvmlDeviceGetName(void *d, char *b, unsigned int n) { lstrcpynA(b, "Stand-in card", n); return d != &now; }
API nvmlDeviceGetUtilizationRates(void *d, unsigned int *u) { u[0] = setting("FAKE_LATEST"); u[1] = 0; return d != &now; }
API nvmlDeviceGetClockInfo(void *d, int type, unsigned int *c) { *c = setting("FAKE_CLOCK"); return type != 0 || d != &now; }
API nvmlDeviceGetMaxClockInfo(void *d, int type, unsigned int *c) { *c = 3000; return type != 0 || d != &now; }

/* Ten readings a call: one of 0 that was there before, then nine around FAKE_LOAD. */
API nvmlDeviceGetSamples(void *d, int type, unsigned long long seen, int *kind, unsigned int *count, sample *s) {
	unsigned int i, load = setting("FAKE_LOAD");
	if (d != &now || type != 1) return 2;
	if (setting("FAKE_NO_SAMPLES")) return 3;
	*kind = 1;
	if (!s) { *count = 10; return 0; }
	if (*count < 10) return 7;
	for (i = 0; i < 10; i++) { s[i].v.d = 0; s[i].at = now + i; s[i].v.u = i ? (i % 2 ? load - 1 : load + 1) : 0; }
	if (seen && s[0].at > seen) return 999;
	now += 9;
	*count = 10;
	return 0;
}
