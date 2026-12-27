# Emulated co-location session with a free host CPU, 27 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

Raw output of 25 runs, all valid, no ejections. As
[the 4-vCPU session](../emulated-20261227-fix), but with **3 vCPUs** on the 4-CPU
container and 6 batch processes (two per vCPU, as before). QEMU 8.2.2 (TCG), guest
kernel `7.0.0-56-generic`.

With 4 vCPUs, QEMU's main thread, which delivers the guest's timers, competes with the
vCPU threads for the host's CPUs. That adds about 5 ms to the p99 of EEVDF
([evidence](../emulated-20261227-diagnosis)) and hides smaller differences. This session
was added after the result of the 4-vCPU one was known, to resolve them; it is less
favourable to Gthulhu.
