import fs from 'node:fs'
import {join} from 'node:path'
import {DatabaseSync} from 'node:sqlite'
import {check,cli,discover,profile} from './core.mjs'
import {group} from './groups.mjs'

cli(import.meta.url,async()=>{
  check(process.argv[2]==='status','status')
  const {api,dir}=discover(),{proxies}=await api('/proxies')
  const parent=Object.entries(proxies).find(([name,p])=>name!=='GLOBAL'&&p.now===group)
  console.log({parent:parent?.[0],selected:proxies[group]?.now,count:proxies[group]?.all?.length})
  const file=join(process.env.LOCALAPPDATA,'ClashSelector','quality.sqlite')
  if (!fs.existsSync(file)) return
  const db=new DatabaseSync(file,{readOnly:true,timeout:5000})
  if(db.prepare("SELECT 1 FROM sqlite_master WHERE name='ranking'").get()){
    const row=db.prepare('SELECT time,data FROM ranking WHERE sub=?').get(profile(dir).current)
    if(row){
      const {Nodes,Scores,Failed,Targets}=JSON.parse(row.data)
      console.log('最近完成轮次',new Date(row.time).toLocaleString())
      console.table(Nodes.map((node,i)=>({排名:i+1,节点:node,综合分:Scores[node].toFixed(2),本轮成功:node in Failed?`${Targets-Failed[node]}/${Targets}`:'未测',当前:node===proxies[group]?.now?'✓':''})))
    }
  }
  console.table(db.prepare('SELECT * FROM events ORDER BY time DESC LIMIT 5').all())
  console.table(db.prepare('SELECT sub,max(time) AS latest,count(*) AS probes FROM probes GROUP BY sub').all())
  db.close()
})
