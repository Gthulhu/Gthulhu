# Emulated co-location session with the priority fix, 27 December 2026

> **QEMU TCG emulated environment, relative comparison only — absolute values are not bare-metal measurements**

Raw output of 40 runs, all valid, no ejections. Same emulator, guest, load, seed and
repetitions as [the session before the fix](../emulated-20261227): QEMU 8.2.2 (TCG, no
KVM), 4 vCPUs on a 4-CPU container, 3 GB, guest kernel `7.0.0-56-generic`.

- `gthulhu-*`: Gthulhu `2dfd190` with qumun
  [`0b0562b`](https://github.com/Gthulhu/qumun/commit/0b0562be01e49032146fff62901af7c1f117e50c). The binary was built before a
  last edit that changed only comments.
- `before`: the `gthulhu-kernel-boost` arm with the unmodified `2dfd190` build.
- `before-slice20`: the same build with a 20 ms policy slice instead of 5 ms.

The two `before` arms ran in the same shuffled session because the speed of the host
drifts: compare arms within a session, not across the two.

```bash
python3 docs/blog/kits/common/summarize.py docs/blog/kits/colocation/emulated-20261227-fix
```
