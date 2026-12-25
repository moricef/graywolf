"""Regenerate vectors.json with detools 0.53.1 (pip install detools==0.53.1)."""
import io, json, os, random
import detools

r = random.Random(20261225)
base = bytes(r.choice(b"\x00\x11\x22\x36\x41\x81\xf0\xff") for _ in range(3000)) + b"\xff" * 900
moved = base[1500:2400] + base[:700] + bytes(r.randbytes(150)) + base[700:1500] + base[2400:]
shifted = bytearray(base)
for i in range(0, len(shifted), 97):
    shifted[i] = (shifted[i] + 4) & 255
cases = {
    "same": (base, base),
    "shifted": (base, bytes(shifted)),
    "moved": (base, moved),
    "unrelated": (base, r.randbytes(700)),
    "shorter": (base, base[:1000]),
    "one-byte": (b"a", b"b"),
    "runs": (b"\x00" * 2000 + b"\xff" * 2000, b"\xff" * 2500 + b"\x00" * 1500),
}
out = []
for name, (a, b) in cases.items():
    p = io.BytesIO()
    detools.create_patch(io.BytesIO(a), io.BytesIO(b), p, compression="none")
    out.append({"name": name, "from": a.hex(), "to": b.hex(), "patch": p.getvalue().hex()})
with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "vectors.json"), "w") as f:
    json.dump(out, f, indent=1)
    f.write("\n")
