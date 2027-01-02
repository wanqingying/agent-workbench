extends SceneTree

signal alarm
var failures := 0

class Guard extends Node3D:
	var calls := 0
	var starts := 0
	func _enter_tree():
		print("enter ", name)
	func _ready():
		starts += 1
		print("ready ", name)
	func hear():
		calls += 1

func check(label: String, ok: bool):
	print(label, ": ", ok)
	if not ok:
		failures += 1

func _initialize():
	run.call_deferred()

func run():
	var station := Guard.new()
	station.name = "Station"
	var guard := Guard.new()
	guard.name = "Guard"
	station.add_child(guard)
	root.add_child(station)
	current_scene = station
	alarm.connect(guard.hear)
	station.remove_child(guard)
	alarm.emit()
	check("detached listener", guard.calls == 1 and not guard.is_inside_tree())
	station.add_child(guard)
	check("reentry", guard.starts == 1)
	guard.process_mode = Node.PROCESS_MODE_PAUSABLE
	paused = true
	alarm.emit()
	check("paused listener", not guard.can_process() and guard.calls == 2)
	paused = false

	for local in [false, true]:
		var shape := CollisionShape3D.new()
		shape.shape = BoxShape3D.new()
		shape.shape.resource_local_to_scene = local
		var template := PackedScene.new()
		check("pack", template.pack(shape) == OK)
		shape.free()
		var a := template.instantiate() as CollisionShape3D
		var b := template.instantiate() as CollisionShape3D
		a.shape.size = Vector3(3, 1, 1)
		print("local=", local, " second width=", b.shape.size.x)
		check("resource identity", (a.shape == b.shape) == (not local))
		check("width", b.shape.size.x == (1.0 if local else 3.0))
		a.free()
		b.free()

	var next := Node3D.new()
	next.name = "Pass"
	if change_scene_to_node(next) != OK:
		quit(2)
		return
	check("transition gap", current_scene == null and is_instance_valid(station) and not station.is_inside_tree())
	await scene_changed
	check("new scene", current_scene == next and not is_instance_valid(guard) and alarm.get_connections().is_empty())
	print("failures=", failures)
	quit(1 if failures else 0)
