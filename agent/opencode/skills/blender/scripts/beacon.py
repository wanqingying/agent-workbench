"""A one-metre trail marker. Coordinates in metres; front faces -Y."""
import bpy


def build():
    colors = {"Slate": (0.025, 0.065, 0.095), "Ivory": (0.78, 0.65, 0.41),
              "Vermilion": (0.82, 0.095, 0.025)}
    materials = {}
    for name, rgb in colors.items():
        mat = materials[name] = bpy.data.materials.new(name)
        shader = next(n for n in mat.node_tree.nodes if n.type == "BSDF_PRINCIPLED")
        shader.inputs["Base Color"].default_value = (*rgb, 1)

    def part(name, color, at, dims):
        bpy.ops.mesh.primitive_cube_add(size=1, location=at)
        obj = bpy.context.object
        obj.name = name
        obj.dimensions = dims
        bpy.ops.object.transform_apply(location=False, rotation=False, scale=True)
        obj.data.materials.append(materials[color])
        edge = obj.modifiers.new("Edge", "BEVEL")
        edge.width = min(0.018, min(dims) / 4)
        edge.segments = 1

    part("Foot", "Slate", (0, 0, 0.08), (0.44, 0.36, 0.16))
    part("Post", "Ivory", (0, 0, 0.44), (0.2, 0.18, 0.60))
    part("Band", "Vermilion", (0, 0, 0.29), (0.22, 0.2, 0.10))
    part("Sign", "Vermilion", (0, 0, 0.8), (0.78, 0.24, 0.40))
    # One continuous outline per arrow avoids coplanar faces at the tip.
    profile = [(-.10, .09), (-.055, .14), (.105, 0), (-.055, -.14), (-.10, -.09), (.005, 0)]
    verts = [(x, y, z) for y in (-.15, -.118) for x, z in profile]
    faces = [tuple(reversed(range(6))), tuple(range(6, 12))]
    for i in range(6):
        j = (i + 1) % 6
        faces.append((i, j, j + 6, i + 6))
    mesh = bpy.data.meshes.new("Arrow")
    mesh.from_pydata(verts, [], faces)
    if mesh.validate():
        raise ValueError("Invalid arrow mesh")
    mesh.materials.append(materials["Ivory"])
    for i, x in enumerate((-0.12, 0.12)):
        arrow = bpy.data.objects.new(f"Chevron_{i}", mesh)
        bpy.context.collection.objects.link(arrow)
        arrow.location = (x, 0, .8)
