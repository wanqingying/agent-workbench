# 实验脚本原文

配合[实验记录](05-lab.md)使用。仅在全新临时目录复现；脚本会清空当前 Blender 场景并覆盖同名 GLB，必须用独立后台进程。把下面的代码块按标题保存到同一目录，A、B、C、D 四个 Python 文件各自独立执行。A 按原运行表达式整理成文件。

在该目录运行（程序名替换为实际绝对路径）。仅 C、D 需要 Godot；导入应在两份 GLB 生成脚本都完成后执行。

```text
blender -b --factory-startup --python-exit-code 1 -P bevel.py
blender -b --factory-startup --python-exit-code 1 -P uv.py
blender -b --factory-startup --python-exit-code 1 -P probe.py
blender -b --factory-startup --python-exit-code 1 -P actions.py
godot --headless --path . --import
godot --headless --path . --script read.gd
godot --headless --path . --script animcheck.gd
```

## bevel.py

```python
import bpy
bpy.ops.wm.read_factory_settings(use_empty=True)
for size in [(1,1,1),(1,1,.04)]:
 for seg in (1,2,4):
  bpy.ops.mesh.primitive_cube_add(size=1)
  o=bpy.context.object
  for v in o.data.vertices:v.co.z*=size[2]
  m=o.modifiers.new('Bevel','BEVEL');m.segments=seg;m.width=.06;m.use_clamp_overlap=True
  a=o.evaluated_get(bpy.context.evaluated_depsgraph_get()).data;a.calc_loop_triangles()
  print(size,seg,len(a.loop_triangles),sorted(set(round(abs(v.co.x),5) for v in a.vertices)))
```

## uv.py

```python
import bpy
bpy.ops.wm.read_factory_settings(use_empty=True)
m=bpy.data.meshes.new('two')
m.from_pydata([(x+i*2,y,0) for i in range(2) for x,y in [(0,0),(1,0),(1,1),(0,1)]],[],[(0,1,2,3),(4,5,6,7)])
o=bpy.data.objects.new('two',m);bpy.context.collection.objects.link(o);o.select_set(True);bpy.context.view_layer.objects.active=o
m.uv_layers.new()
for i,l in enumerate(m.uv_layers.active.data):l.uv=(m.vertices[i].co.x/4,m.vertices[i].co.y/4)
for px in [4,8,16]:
    bpy.ops.object.mode_set(mode='EDIT');bpy.ops.mesh.select_all(action='SELECT');bpy.ops.uv.select_all(action='SELECT')
    print(bpy.ops.uv.pack_islands(rotate=False,margin_method='FRACTION',margin=px/1024,shape_method='AABB'))
    bpy.ops.object.mode_set(mode='OBJECT')
    for axis in (0,1):
        u=[round(v.uv[axis]*1024,3) for v in m.uv_layers.active.data];print(px,axis,u)
```

## probe.py

```python
import bpy, pathlib, json, struct
p=pathlib.Path(__file__).parent
print(bpy.app.version_string)
bpy.ops.wm.read_factory_settings(use_empty=True)
for i,(name,smooth,uv,two) in enumerate([('Smooth',1,0,0),('Flat',0,0,0),('Chart',1,1,0),('Split',1,0,1),('FlatChart',0,1,0)]):
    bpy.ops.mesh.primitive_cube_add(location=(i*3,-2,1))
    o=bpy.context.object;o.name=name;m=o.data
    if not uv: m.uv_layers.remove(m.uv_layers.active)
    for j in range(two+1):m.materials.append(bpy.data.materials.new(name+str(j)))
    for f in m.polygons:
        f.use_smooth=bool(smooth)
        f.material_index=int(two and f.index==0)
bpy.ops.export_scene.gltf(filepath=str(p/'test.glb'),export_format='GLB',export_tangents=False,export_animations=False,export_yup=True)
d=(p/'test.glb').read_bytes();a=json.loads(d[20:20+struct.unpack_from('<I',d,12)[0]])
for n in a['nodes']:
    print(n['name'],n['translation'],[(a['accessors'][q['attributes']['POSITION']]['count'],a['accessors'][q['indices']]['count']) for q in a['meshes'][n['mesh']]['primitives']])
```

## actions.py

```python
import bpy, pathlib, json, struct
p=pathlib.Path(__file__).parent/'anim'
p.mkdir(exist_ok=True)
bpy.ops.wm.read_factory_settings(use_empty=True)
for i in range(2):
    bpy.ops.mesh.primitive_cube_add(location=(i*3,0,0))
    o=bpy.context.object;o.name='Part'+str(i)
    o.keyframe_insert(data_path='location',frame=1)
    o.location.z=1+i
    o.keyframe_insert(data_path='location',frame=25)
    ad=o.animation_data;act=ad.action;act.name='Lift'+str(i)
    ad.action=None
    t=ad.nla_tracks.new();t.name='Raise'
    t.strips.new(act.name,1,act)
for mode in ['ACTIONS','NLA_TRACKS']:
    file=p/(mode+'.glb')
    bpy.ops.export_scene.gltf(filepath=str(file),export_format='GLB',export_animation_mode=mode)
    d=file.read_bytes();a=json.loads(d[20:20+struct.unpack_from('<I',d,12)[0]])
    print(mode,[(x['name'],sorted({a['nodes'][c['target']['node']]['name'] for c in x['channels']})) for x in a.get('animations',[])])
```

## project.godot

```ini
config_version=5
[application]
config/name="GeometryLab0102"
```

## read.gd

```gdscript
extends SceneTree
func _init():
    var scene = load("res://test.glb").instantiate()
    for n in scene.find_children("*", "MeshInstance3D", true, false):
        var counts = []
        for i in n.mesh.get_surface_count():
            counts.append([n.mesh.surface_get_array_len(i), n.mesh.surface_get_array_index_len(i)])
        print(n.name, n.position, counts)
    scene.free()
    quit()
```

## animcheck.gd

```gdscript
extends SceneTree
func _init():
    for file in ["ACTIONS", "NLA_TRACKS"]:
        var scene = load("res://anim/"+file+".glb").instantiate()
        var player = scene.find_children("*", "AnimationPlayer", true, false)[0]
        for name in player.get_animation_list():
            var clip = player.get_animation(name)
            var paths = []
            for i in clip.get_track_count():
                paths.append([clip.track_get_path(i),clip.track_get_type(i),clip.track_get_key_count(i),clip.track_get_key_value(i,0),clip.track_get_key_value(i,clip.track_get_key_count(i)-1)])
            print(file, " ", name, " ", paths)
        scene.free()
    quit()
```
