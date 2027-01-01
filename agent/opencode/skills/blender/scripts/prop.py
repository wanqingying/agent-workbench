"""Blender 5.3 background driver: build a static prop, inspect the exported GLB."""
import argparse
import json
import math
from pathlib import Path
import runpy
import sys

import bpy
from mathutils import Vector


def finished(result):
    if "FINISHED" not in result:
        raise RuntimeError(result)


def measure():
    bpy.context.view_layer.update()
    graph = bpy.context.evaluated_depsgraph_get()
    low = [math.inf] * 3
    high = [-math.inf] * 3
    triangles = 0
    materials = set()
    meshes = []
    for obj in bpy.context.scene.objects:
        if obj.type != "MESH":
            raise ValueError(f"Static meshes only: {obj.name} ({obj.type})")
        ev = obj.evaluated_get(graph)
        mesh = ev.data
        mesh.calc_loop_triangles()
        if not mesh.loop_triangles or any(t.area <= 0 for t in mesh.loop_triangles):
            raise ValueError(f"Empty mesh or degenerate triangle: {obj.name}")
        triangles += len(mesh.loop_triangles)
        meshes.append(obj.name)
        materials.update(s.material.name for s in ev.material_slots if s.material)
        for v in mesh.vertices:
            for i, x in enumerate(ev.matrix_world @ v.co):
                if not math.isfinite(x):
                    raise ValueError(f"Invalid coordinate: {obj.name}")
                low[i] = min(x, low[i])
                high[i] = max(x, high[i])
    if not triangles:
        raise ValueError("No mesh triangles")
    return dict(triangles=triangles, meshes=sorted(meshes), materials=sorted(materials),
                bounds=[low, high])


def review(folder, bounds, wide, details):
    lo, hi = map(Vector, bounds)
    center = (lo + hi) / 2
    size = (hi - lo).length
    scene = bpy.context.scene
    scene.render.engine = "CYCLES"
    scene.cycles.device = "CPU"
    scene.cycles.samples = 8
    scene.render.resolution_x = scene.render.resolution_y = 384
    scene.render.resolution_percentage = 100
    scene.render.image_settings.file_format = "PNG"
    scene.world = bpy.data.worlds.new("Studio")
    scene.world.color = (0.15, 0.17, 0.21)
    for position, energy in [((-3, -4, 5), 3), ((4, 2, 3), 2)]:
        bpy.ops.object.light_add(type="SUN")
        light = bpy.context.object
        light.rotation_euler = (-Vector(position)).to_track_quat("-Z", "Y").to_euler()
        light.data.energy = energy
    bpy.ops.object.camera_add()
    cam = scene.camera = bpy.context.object
    cam.data.type = "ORTHO"
    cam.data.clip_start, cam.data.clip_end = size / 100, size * 10
    shots = {}

    def shoot(name, direction, target=center, span=size * 1.08, width=384, height=384):
        offset = Vector(direction).normalized() * size * 2
        cam.location = target + offset
        cam.rotation_euler = (-offset).to_track_quat("-Z", "Y").to_euler()
        cam.data.ortho_scale = span
        scene.render.resolution_x, scene.render.resolution_y = width, height
        scene.render.filepath = str(folder / f"{name}.png")
        finished(bpy.ops.render.render(write_still=True))
        shots[name] = dict(target=list(target), direction=direction, span=span, pixels=[width, height])

    shoot("hero", (3, -5, 3))
    shoot("back", (-3, 5, 2))
    shoot("front", (0, -1, 0))
    if wide or details:
        # A low fill reveals undersides hidden from the two overhead lights.
        bpy.ops.object.light_add(type="SUN")
        fill = bpy.context.object
        fill.rotation_euler = Vector((-4, 5, 1)).to_track_quat("-Z", "Y").to_euler()
        fill.data.energy = 2.2
        scene.world.color = (.38, .43, .5)
    if wide:
        for name, direction in [("spread", (.32, -1, .135)), ("profile", (1, 0, 0))]:
            # Fit the projected mesh, not the world-space diagonal of a long asset.
            rot = (-Vector(direction)).to_track_quat("-Z", "Y")
            inv = rot.inverted()
            low, high = [math.inf] * 2, [-math.inf] * 2
            for obj in scene.objects:
                if obj.type != "MESH":
                    continue
                matrix = inv.to_matrix().to_4x4() @ obj.matrix_world
                for vertex in obj.data.vertices:
                    p = matrix @ vertex.co
                    for i in range(2):
                        low[i], high[i] = min(low[i], p[i]), max(high[i], p[i])
            target = Vector(((low[0]+high[0])/2, (low[1]+high[1])/2, (inv @ center).z))
            span = max(high[0]-low[0], (high[1]-low[1])*2) * 1.1
            shoot(name, direction, rot @ target, span, 1024, 512)
    for index, (x, y, z, span) in enumerate(details, 1):
        shoot(f"detail-{index}", (.85, -1, .18), Vector((x, y, z)), span, 768, 576)
    return shots


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("builder", type=Path)
    parser.add_argument("out", type=Path)
    parser.add_argument("--max-tris", type=int)
    parser.add_argument("--wide", action="store_true", help="Add low front and side views")
    parser.add_argument("--detail", type=float, nargs=4, action="append", default=[],
                        metavar=("X", "Y", "Z", "WIDTH"), help="World-space focus and frame width")
    args = parser.parse_args(sys.argv[sys.argv.index("--") + 1:])
    for detail in args.detail:
        if not all(map(math.isfinite, detail)) or detail[3] < 1e-6:
            parser.error("--detail requires finite values and WIDTH >= 0.000001")
    if not bpy.app.background or bpy.data.filepath:
        raise RuntimeError("Start a fresh background process without a .blend")
    out = args.out.resolve()
    out.mkdir(parents=True, exist_ok=False)
    glb = str(out / "prop.glb")
    finished(bpy.ops.wm.read_factory_settings(use_empty=True))
    runpy.run_path(str(args.builder.resolve()))["build"]()
    source = measure()
    finished(bpy.ops.wm.save_as_mainfile(filepath=str(out / "prop.blend")))
    finished(bpy.ops.export_scene.gltf(filepath=glb, export_format="GLB",
                                      export_apply=True, export_animations=False))
    finished(bpy.ops.wm.read_factory_settings(use_empty=True))
    finished(bpy.ops.import_scene.gltf(filepath=glb))
    actual = measure()
    if args.max_tris is not None and actual["triangles"] > args.max_tris:
        raise ValueError(f"Triangle budget exceeded: {actual['triangles']} > {args.max_tris}")
    for a, b in zip(source["bounds"], actual["bounds"]):
        if any(not math.isclose(x, y, abs_tol=1e-5, rel_tol=1e-5) for x, y in zip(a, b)):
            raise ValueError(f"Bounds changed: {source} -> {actual}")
    shots = review(out, actual["bounds"], args.wide, args.detail)
    report = dict(blender=bpy.app.version_string, source=source, reimport=actual)
    if args.wide or args.detail:
        report["shots"] = shots
    (out / "report.json").write_text(json.dumps(report, indent=2), encoding="utf-8")


if __name__ == "__main__":
    main()
