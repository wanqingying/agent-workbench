#!/usr/bin/env python3
"""Regenerate providers.commandcode.models in opencode.jsonc from GOAT data.

Pipeline:
    1. Read agent/tools/models-goat-catalog.json (fetched by fetch-goat-models.py).
    2. Rank by value = score / comprehensive_price, drop Contributor, keep the
       top PCT% (default 50).
    3. Add a curated set of high-value models that Command Code has not scored
       yet (so they are not silently dropped by the value cut).
    4. Map each model to its Command Code API id (api/providers endpoint) and
       enrich capabilities/limits from docs/models-prices.json.
    5. Rewrite providers.commandcode.models in the target opencode config.

Usage:
    python3 agent/tools/gen-commandcode-config.py                 # print summary
    python3 agent/tools/gen-commandcode-config.py --dry-run       # print JSON only
    python3 agent/tools/gen-commandcode-config.py --write         # patch config
"""

import argparse
import json
import os
import re
import sys
import urllib.request

SCRIPT_DIR = os.path.dirname(os.path.abspath(__file__))
CATALOG = os.path.join(SCRIPT_DIR, "models-goat-catalog.json")
PRICES = os.path.join(
    os.path.dirname(os.path.dirname(SCRIPT_DIR)), "docs", "models-prices.json")
CONFIG = os.path.join(
    os.path.dirname(SCRIPT_DIR), "opencode", "opencode.jsonc")
API_URL = "https://api.commandcode.ai/provider/v1/models"

# models Command Code has not scored yet but which are worth keeping
KEEP_UNSCORED = [
    "DeepSeek V4.1 Flash",
    "Qwen 3.8 Flash",
    "Qwen 3.8 Max 0902",
    "Tencent Hy4 Preview",
]

# free models: not on the GOAT plan page, but zero-cost and worth keeping
KEEP_FREE = [
    {"name": "LongCat 2.0 (free)", "id": "meituan/LongCat-2.0:free",
     "context": "1M", "reasoning": False, "tool_call": True},
    {"name": "Laguna S 2.1 (free)", "id": "poolside/laguna-s-2.1-free",
     "context": "256K", "reasoning": True, "tool_call": True},
]


def norm(s):
    return re.sub(r"[^a-z0-9]", "", str(s).lower())


def comprehensive(m, h=0.98, k=0.004):
    pin, pout = float(m["pin"]), float(m["pout"])
    cr = m["cr"] if m.get("cr") is not None else 0.1 * pin
    cw = m["cw"] if m.get("cw") is not None else 1.0 * pin
    return h * cr + (1.0 - h) * cw + k * pout


def parse_ctx(s):
    match = re.match(r"([\d.]+)\s*([MK])", str(s).strip().upper())
    if not match:
        return None
    value = float(match.group(1))
    return int(value * 1_000_000) if match.group(2) == "M" else int(value * 1_000)


def load_api_ids():
    req = urllib.request.Request(API_URL, headers={
        "User-Agent": "gen-commandcode-config/1.0",
        "Authorization": "Bearer " + os.environ.get("COMMANDCODE_API_KEY", ""),
    })
    with urllib.request.urlopen(req, timeout=60) as r:
        data = json.load(r)
    rows = data.get("data", data) if isinstance(data, dict) else data
    return {norm(m.get("name", "")): m.get("id") for m in rows}


def build_price_index():
    with open(PRICES) as f:
        prices = json.load(f)
    index = {}
    for prov in prices.values():
        for mid, m in prov.get("models", {}).items():
            for name in (m.get("id", mid), m.get("name", "")):
                index.setdefault(norm(name), m)
    return index


def select(catalog, top_percent, exclude):
    needles = [s.lower() for s in exclude]
    rows = [m for m in catalog
            if not any(n in m["name"].lower() for n in needles)]
    scored = [m for m in rows if m.get("intelligence")]
    scored.sort(key=lambda m: m["intelligence"] / comprehensive(m), reverse=True)
    n = max(1, round(len(scored) * top_percent / 100))
    picked = scored[:n]
    by_name = {m["name"]: m for m in catalog}
    for name in KEEP_UNSCORED:
        if name not in [m["name"] for m in picked] and name in by_name:
            picked.append(by_name[name])
    return picked


def model_key(api_id):
    key = api_id.split("/")[-1].lower()
    return re.sub(r"[^a-z0-9]+", "-", key).strip("-")


def build_entry(goat, api_id, meta):
    cost = {"input": goat["pin"], "output": goat["pout"]}
    cache = {key: goat[src] for key, src in (("read", "cr"), ("write", "cw")) if goat.get(src) is not None}
    if cache:
        cost["cache"] = cache
    modalities = meta.get("modalities") or {
        "input": ["text"], "output": ["text"]}
    limit = meta.get("limit") or {}
    context = parse_ctx(goat.get("context")) or limit.get("context") or 128000
    output = limit.get("output") or 32768
    entry = {
        "name": goat["name"],
        "modelID": api_id,
        "capabilities": {
            "tools": bool(meta.get("tool_call", True)),
            "input": modalities["input"], "output": modalities["output"],
        },
    }
    if meta.get("release_date"):
        entry["releaseDate"] = meta["release_date"]
    if "reasoning" in meta:
        entry["capabilities"]["reasoning"] = {"supported": bool(meta["reasoning"])}
    entry["limit"] = {"context": context, "output": output}
    entry["cost"] = cost
    return entry


def main():
    ap = argparse.ArgumentParser(description=__doc__,
                                 formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--catalog", default=CATALOG)
    ap.add_argument("--config", default=CONFIG)
    ap.add_argument("--top-percent", type=float, default=50)
    ap.add_argument("--exclude", action="append", default=["Contributor"])
    ap.add_argument("--dry-run", action="store_true")
    ap.add_argument("--write", action="store_true")
    args = ap.parse_args()

    with open(args.catalog) as f:
        catalog = json.load(f)
    if not os.path.isfile(PRICES):
        ap.error("run python3 agent/tools/fetch-model-prices.py from the repository root first")
    prices = build_price_index()
    api = load_api_ids()
    picked = select(catalog, args.top_percent, args.exclude)

    models, missing = {}, []
    for goat in picked:
        api_id = api.get(norm(goat["name"]))
        if not api_id:
            missing.append(goat["name"])
            continue
        meta = prices.get(norm(goat["name"])) or prices.get(norm(api_id)) or {}
        key = model_key(api_id)
        if key in models:
            ap.error(f"duplicate model key: {key}")
        models[key] = build_entry(goat, api_id, meta)

    for f in KEEP_FREE:
        models[model_key(f["id"])] = build_entry(dict(f, pin=0, pout=0, cr=0), f["id"], f)

    for name in missing:
        print(f"WARN no API id for: {name}", file=sys.stderr)

    if args.dry_run:
        print(json.dumps(models, indent=2))
        return

    print(f"selected {len(models)} models "
          f"(top {args.top_percent:g}% value + {len(KEEP_UNSCORED)} unscored keeps)")
    for i, (key, m) in enumerate(models.items(), 1):
        print(f"  {i:>2} {key:26} {m['modelID']:34} "
              f"in ${m['cost']['input']} out ${m['cost']['output']}")

    if not args.write:
        print("\n(dry run; pass --write to patch the config)")
        return

    if missing or not picked:
        ap.error("incomplete model selection; review --dry-run before updating the catalog")
    with open(args.config, encoding="utf-8") as f:
        text = f.read()
    replaced = patch_models(text, models)
    if replaced == text:
        print("config already up to date")
        return
    with open(args.config, "w", encoding="utf-8") as f:
        f.write(replaced)
    print(f"\npatched {args.config}")


def patch_models(text, models_obj):
    """Preserve JSONC comments and verify that only Command Code changed."""
    def clean(s):
        return re.sub(r"^[ \t]*//.*$", lambda m: " " * len(m[0]), s, flags=re.M)
    data = clean(text)
    expected = json.loads(data)
    old = expected["providers"]["commandcode"]["models"]
    expected["providers"]["commandcode"]["models"] = models_obj
    for match in re.finditer(r'"models"\s*:\s*(?=\{)', data):
        start = match.end()
        value, end = json.JSONDecoder().raw_decode(data, start)
        if value != old:
            continue
        indent = len(data[:match.start()].split("\n")[-1])
        body = json.dumps(models_obj, indent=2).replace("\n", "\n" + " " * indent)
        result = text[:start] + body + text[end:]
        if json.loads(clean(result)) == expected:
            return result
    raise SystemExit("could not safely replace providers.commandcode.models")


if __name__ == "__main__":
    main()
