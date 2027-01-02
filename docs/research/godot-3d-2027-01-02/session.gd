extends SceneTree

# One gold per chest. The ledger is the only source of truth.
class Run extends RefCounted:
	signal opened(id: String)
	const KNOWN := ["station/east", "pass/west"]
	var ledger: Dictionary = {}
	var active := true

	func try_open(id: String) -> bool:
		if not active or id not in KNOWN or ledger.has(id):
			return false
		ledger[id] = true
		opened.emit(id)
		return true

	func snapshot() -> String:
		return JSON.stringify({"version": 1, "opened": ledger.keys()})

	func restore(raw: String) -> bool:
		var dto = JSON.parse_string(raw)
		if not dto is Dictionary or dto.get("version") != 1 or not dto.get("opened") is Array:
			return false
		var candidate := {}
		for id in dto.opened:
			if not id is String or id not in KNOWN or candidate.has(id):
				return false
			candidate[id] = true
		ledger = candidate
		return true

var run := Run.new()
var notices := 0
var failed := 0

func on_opened(id: String):
	notices += 1
	if notices == 1:
		check("reentrant", not run.try_open(id))

func check(label: String, ok: bool):
	print(label, ": ", ok)
	if not ok:
		failed += 1

func _initialize():
	run.opened.connect(on_opened)
	run.active = false
	check("locked", not run.try_open("station/east"))
	run.active = true
	check("first", run.try_open("station/east"))
	var saved := run.snapshot()
	check("duplicate", not run.try_open("station/east") and notices == 1)
	check("other", run.try_open("pass/west") and run.ledger.size() == 2)
	for raw in ['{"version":2,"opened":[]}', '{"version":1,"opened":["station/east","unknown"]}', '{"version":1,"opened":["pass/west","pass/west"]}']:
		check("rejected", not run.restore(raw) and run.ledger.size() == 2)
	check("restore silently", run.restore(saved) and notices == 2 and run.ledger.size() == 1)
	check("return", not run.try_open("station/east") and run.try_open("pass/west"))
	run = Run.new()
	check("restart", run.ledger.is_empty())
	print("failures=", failed)
	quit(1 if failed else 0)
