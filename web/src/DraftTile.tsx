import {useEffect, useState} from 'react'
import {fileName} from './api'
import {bytes} from './files'
import {format, extension, imageMime, decode, symbol} from './formats'
import {Icon} from './art'
import {useT} from './language'

type Sample = {source:File, url?:string, excerpt?:string, width?:number}

// Preview local data only. Text, including Markdown, is rendered literally.
export function DraftTile({file,remove}:{file:File,remove:()=>void}){
  const t=useT()
  const name=fileName(file.name,t('Attachment','附件'))
  const kind=format(name)
  const [sample,show]=useState<Sample>()
  const current=sample?.source===file?sample:undefined
  useEffect(()=>{
    if(kind==='image' && file.size<=16*1024*1024){
      const url=URL.createObjectURL(file.slice(0,file.size,imageMime(name)))
      show({source:file,url})
      return ()=>URL.revokeObjectURL(url)
    }
    if(kind==='text'||kind==='markdown'||kind==='table'){
      let stopped=false
      void file.slice(0,2048).arrayBuffer().then(data=>{
        if(!stopped)show({source:file,excerpt:decode(new Uint8Array(data),true,file.size>2048)?.trim()})
      }).catch(()=>{})
      return ()=>{stopped=true}
    }
  },[file,name,kind])
  const size=bytes(file.size)
  const type=extension(name).slice(0,8).toUpperCase()||t('File','文件')
  return <div role="listitem" className="attachment-draft draft-tile" title={name+' · '+size}
    style={current?.url?{width:current.width??88,height:88}:undefined}>
    {current?.url?<img className="draft-picture" alt={name+' · '+size} src={current.url}
      onLoad={e=>{
        const {naturalWidth:w,naturalHeight:h}=e.currentTarget
        if(h) show({...current,width:Math.round(88*Math.min(16/9,Math.max(0.75,w/h)))})
      }}
      onError={()=>show({source:file})}/>:
    <div className="draft-document">
      <div className="draft-sample" aria-hidden="true">{current?.excerpt?<span>{current.excerpt}</span>:<Icon name={symbol(kind)} size={26}/>}</div>
      <bdi dir="auto">{name}</bdi>
      <small><span>{type}</span><span>{size}</span></small>
    </div>}
    <button type="button" className="icon attachment-remove" title={t('Remove attachment','移除附件')}
      aria-label={t('Remove ','移除 ')+name} onClick={remove}><Icon name="close" size={13}/></button>
  </div>
}
