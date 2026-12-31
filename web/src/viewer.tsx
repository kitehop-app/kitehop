import {useCallback,useEffect,useLayoutEffect,useRef,useState} from 'react'
import {useAPI} from './live'
import {type Message} from './api'
import {imageZoom,clampZoom} from './imageZoom'
import {useImageMenu} from './imageMenu'
import {Icon} from './art'
import {bytes,fileError} from './files'
import {format,symbol,addPage,closePage,openWebPage,retainedPages,webPageID,markdownLines,type Page,type PreviewPage} from './formats'
import {useT} from './language'
import {useLifetime} from './live'
import {load,type Preview,type Section} from './reader'
import type {FileReport} from './feed'
import type {PanelStatus} from './webPanel'
import type {PDFDocumentProxy} from 'pdfjs-dist'

export function usePages(report:FileReport|undefined,items:Message[]|undefined,enabled:boolean,
  device:string,archive:boolean,notify:(notice:string)=>void) {
  const [state,set]=useState<{active:string,pages:PreviewPage[],full?:boolean}>({active:'',pages:[]})
  const pages=retainedPages(state.pages,device,archive,items,p=>{
    const current=report?.data?.files.get(p.id)
    return enabled && report?.device===p.device && !report.signal.aborted && !!current?.complete && !current.cleared
  })
  const active=pages.find(p=>p.id===state.active)
  const t=useT()
  const full=t('Close a web tab before opening another.','请先关闭一个网页页签。')
  // A fresh report can arrive before the history stream or vice versa.
  // Retire a tab permanently as soon as either source invalidates it.
  useLayoutEffect(()=>{
    if(state.full)notify(full)
    if(state.full||pages.length!==state.pages.length)set({pages,active:active?.id||''})
  },[pages.length,state,active,notify,full])
  function open(m:Message){
    const f=report?.data?.files.get(m.id)
    if(!enabled||!m.file||!report||!f?.complete||f.cleared)return
    const file={device:report.device,id:m.id,name:m.file,size:f.size??f.saved}
    set(old=>({active:m.id,pages:addPage(old.pages,file)}))
  }
  const openLink=useCallback((message:string,url:string)=>{
    if(!device)return
    const id=webPageID()
    set(old=>openWebPage(old.pages,device,archive,message,url,id)??{...old,full:true})
  },[device,archive])
  const close=useCallback((id:string)=>set(old=>closePage(old.pages,old.active,id)),[])
  return {pages,active,open,openLink,close,select:(id:string)=>set(old=>({...old,active:id}))}
}

// Preserve a keyboard destination when a pane opens or closes.
export function usePanelFocus(panel:string,count:number,split:boolean) {
  const previous=useRef({panel:'',count:0,split:false})
  useLayoutEffect(()=>{
    const old=previous.current
    previous.current={panel,count,split}
    if(document.querySelector("dialog[open]"))return
    const hiddenFocus=old.split&&!split&&(document.activeElement===document.body||document.activeElement?.closest('.work-area[inert]'))
    if(!hiddenFocus && old.panel===panel && (count>=old.count||document.activeElement!==document.body))return
    const focus=(selector:string)=>{
      const target=document.querySelector<HTMLElement>(selector)
      target?.focus({preventScroll:true})
      return target && document.activeElement===target
    }
    if(panel==='device-list') {focus('.device-sidebar input');return}
    if(panel==='devices') {focus('.device-page .top button.device-back');return}
    if(panel==='settings') {focus('.settings-page .top button');return}
    if(panel) {focus('.tabstrip [aria-selected=true]');return}
    if(document.activeElement?.matches('nav button,.home-tab button'))return
    if((old.panel==='devices'||old.panel==='device-list')&&focus('.devices-link'))return
    const trigger=old.panel==='settings'?'.settings-link':`.file-card[data-id="${CSS.escape(old.panel)}"] .file-open`
    if(!focus(trigger)&&!focus('.home-tab [role=tab]')&&!focus('nav .selected'))focus('.conversation button.mobile')
  },[panel,count,split])
}

type Tabs=ReturnType<typeof usePages>
export function TabBar({tabs,home,select,split,webStates}:{tabs:Tabs,home:string,select:(id:string)=>void,split:boolean,webStates:Record<string,PanelStatus>}){
  const t=useT()
  const bar=useRef<HTMLDivElement>(null)
  const current=tabs.active?.id||''
  const order=tabs.pages.map(p=>p.id)
  const counts=new Map<string,number>()
  const labels=tabs.pages.map(p=>{
    const url='url' in p?webStates[p.id]?.url||p.url:undefined
    const label=url?new URL(url).host:p.name
    const ordinal=(counts.get(label)||0)+1
    counts.set(label,ordinal)
    return {url,label,ordinal}
  })
  if(!split)order.unshift('')
  // Re-check the visible span after resizing, including the sticky Home tab.
  useLayoutEffect(()=>{
    const strip=bar.current!
    const tab=strip.querySelector<HTMLElement>('[aria-selected=true]')?.parentElement
    if(!tab || !current)return
    const reveal=()=>{
      const bounds=strip.getBoundingClientRect()
      const selected=tab.getBoundingClientRect()
      const inset=strip.querySelector<HTMLElement>('.home-tab')?.offsetWidth??0
      const left=bounds.left+inset+6
      if(selected.left<left)strip.scrollLeft+=selected.left-left
      else if(selected.right>bounds.right-6)strip.scrollLeft+=selected.right-bounds.right+6
    }
    reveal()
    const observer=new ResizeObserver(reveal)
    observer.observe(strip)
    observer.observe(tab)
    return ()=>observer.disconnect()
  },[current,split,order.length])
  function keyDown(e:React.KeyboardEvent,i:number) {
    if(e.key==='Delete' && order[i]) {e.preventDefault();tabs.close(order[i]);return}
    const next={ArrowLeft:-1,ArrowRight:1,Home:0,End:0}[e.key]
    if (next===undefined) return
    e.preventDefault()
    const index=e.key==='Home'?0:e.key==='End'?order.length-1:(i+next+order.length)%order.length
    select(order[index])
    bar.current?.querySelectorAll<HTMLElement>('[role=tab]')[index]?.focus()
  }
  return <div className="tabstrip" role="tablist" aria-label={t('Open previews','打开的预览')} ref={bar}
    onWheel={e=>{if(!e.deltaX&&e.deltaY) e.currentTarget.scrollLeft+=e.deltaY}}>
    {order.map((id,i)=>{
      const {label,url,ordinal}=labels[split?i:i-1]??{label:home}
      const kind=id&&!url?format(label):undefined
      const repeated=id&&(counts.get(label)??0)>1
      return <div className={'tab '+(current===id?'current ':'')+(!id?'home-tab':'')} key={id}
        onKeyDown={e=>keyDown(e,i)}
        onAuxClick={e=>{if(id&&e.button===1) tabs.close(id)}}>
        <button role="tab" aria-selected={current===id} tabIndex={current===id?0:-1} title={url||label} onClick={()=>select(id)}>
          <span className={'type '+(url?'web':kind)}><Icon name={url?'globe':kind?symbol(kind):'message'} size={16}/></span>
          <bdi>{label}</bdi>{repeated&&<small>{ordinal}</small>}
        </button>
        {id&&<button className="tab-close" aria-label={t('Close ','关闭 ')+label+(repeated?' '+ordinal:'')} onClick={()=>tabs.close(id)}><Icon name="close" size={14}/></button>}
      </div>
    })}
  </div>
}

function DocumentPage({section,type}:{section:Section,type:Preview['type']}){
  const t=useT()
  const lines=type==='markdown'&&section.text&&markdownLines(section.text)
  return <>
    {section.text&& (lines && lines.length<=2000 ? <div className="markdown">
      {lines.map((s,i)=>/^# /.test(s)?<h2 key={i}>{s.slice(2)}</h2>:/^#{2,6} /.test(s)?<h3 key={i}>{s.replace(/^#+ /,'')}</h3>:
        <div key={i}>{s.replace(/^[-*] /,'• ')||<br/>}</div>)}
    </div>:<pre dir="auto">{section.text}</pre>)}
    {section.rows && <table>
      {type==='archive'&&<thead><tr><th>{t('Name','名称')}</th><th>{t('Size','大小')}</th></tr></thead>}
      <tbody>{section.rows.map((row,i)=><tr key={i}>
        {row.map((cell,j)=><td dir="auto" key={j}>{type==='archive'&&j===1&&cell?bytes(Number(cell)):cell}</td>)}
      </tr>)}</tbody>
    </table>}
  </>
}

function PdfCanvas({pdf,page,zoom,fail,restore}:{pdf:PDFDocumentProxy,page:number,zoom:number,fail:()=>void,restore:()=>void}){
  const mount=useRef<HTMLDivElement>(null)
  useEffect(()=>{
    const root=mount.current!
    let dead=false, cancel=()=>{}
    const render=async()=>{
      const sheet=await pdf.getPage(page+1)
      try {
        if (dead)return
        const normal=sheet.getViewport({scale:1})
        if (!(normal.width>0 && normal.height>0)) throw Error('invalid')
        const width=Math.min(920,Math.max(240,root.clientWidth-44))*zoom
        const scale=Math.min(2,devicePixelRatio,Math.sqrt(12_000_000/(width*width*normal.height/normal.width)))
        const vp=sheet.getViewport({scale:width*scale/normal.width})
        if (!(vp.width>0 && vp.width<=16384 && vp.height>0 && vp.height<=16384))throw Error('invalid')
        const canvas=document.createElement('canvas')
        canvas.width=Math.ceil(vp.width)
        canvas.height=Math.ceil(vp.height)
        canvas.style.width=width+'px'
        const task=sheet.render({canvas,viewport:vp})
        cancel=()=>task.cancel()
        await task.promise
        // A zoom keeps the old canvas and scroll extent until its replacement is ready.
        if(!dead){root.replaceChildren(canvas);restore()}
      } finally {
        cancel=()=>{}
        sheet.cleanup()
      }
    }
    render().catch(()=>{if(!dead)fail()})
    return ()=>{dead=true;cancel()}
  },[pdf,page,zoom])
  return <div className="pdf-page" ref={mount}/>
}

function Playback({url,audio,mark,fail}:{url:string,audio:boolean,mark:Page['mark'],fail:()=>void}){
  const mount=useRef<HTMLDivElement>(null)
  const error=useRef(fail)
  error.current=fail
  useLayoutEffect(()=>{
    const element=document.createElement(audio?'audio':'video')
    element.controls=true
    element.preload='metadata'
    element.setAttribute('playsinline','')
    element.crossOrigin='use-credentials'
    element.onloadedmetadata=()=>{if(mark.time)element.currentTime=mark.time}
    element.ontimeupdate=()=>{mark.time=element.currentTime}
    element.onerror=()=>error.current()
    mount.current!.append(element)
    element.src=url
    return ()=>{
      element.onerror=element.ontimeupdate=element.onloadedmetadata=null
      if (element.readyState>=1) mark.time=element.currentTime
      element.pause()
      element.removeAttribute('src')
      element.load()
      element.remove()
    }
  },[url,audio,mark])
  return <div className="player" ref={mount}/>
}

export function Viewer({file,source,notify,remove}:{file:Page,source?:string,notify:(s:string)=>void,remove?:()=>void}){
  const t=useT()
  const api=useAPI()
  const mark=file.mark
  const [preview,setPreview]=useState<Preview>()
  const [issue,setIssue]=useState('')
  const [zoom,setZoom]=useState(mark.zoom)
  const [rotation,setRotation]=useState(mark.rotation)
  const [page,setPage]=useState(mark.page)
  const [busy,setBusy]=useState(false)
  const life=useLifetime()
  const area=useRef<HTMLDivElement>(null)
  useEffect(()=>{
    // Leaving a failed preview tears down its resources just like switching tabs.
    if(issue)return
    const ctl=new AbortController()
    const {signal}=ctl
    setPreview(undefined)
    load(api,file,signal).then(data=>{if(!signal.aborted)setPreview(data)}).catch(err=>{
      if (!signal.aborted)setIssue(err?.name==='PasswordException'?'locked':err?.message||'invalid')
    })
    return ()=>ctl.abort()
  },[api,file,issue])
  function restore(){area.current?.scrollTo(mark.x,mark.y)}
  useLayoutEffect(restore,[preview,page])
  const photo=useRef<HTMLImageElement>(null)
  const gestures=useRef<ReturnType<typeof imageZoom>|null>(null)
  useLayoutEffect(()=>{
    if(preview?.type!=='image'||!area.current||!photo.current)return
    const controls=imageZoom(area.current,photo.current,mark,setZoom)
    gestures.current=controls
    return ()=>{controls.close();gestures.current=null}
  },[preview,mark,rotation])
  const pictures=useImageMenu({
    lookup:id=>file.id===id&&preview?.type==='image'&&!issue?{...file,rotation}:undefined,
    notify,busy,save:()=>void save(),remove,
  })
  async function save(){
    const signal=life.current
    if (!signal||signal.aborted||busy)return
    setBusy(true)
    try {
      const done=await api.fileAction(file.device,file.id,'export',signal)
      if(!signal.aborted)notify(done==='download'?t('Download started','已开始保存'):t('File saved','文件已保存'))
    }catch(e){if(!signal.aborted)notify(fileError(e,t))}
    finally{if(!signal.aborted)setBusy(false)}
  }
  const kind=format(file.name)
  const doc=preview && 'doc' in preview?preview.doc:undefined
  const count=preview?.type==='pdf'?preview.pdf.numPages:doc?.sections.length??1
  const fail=()=>{setPreview(undefined);setIssue('invalid')}
  const zoomable=preview?.type==='image'||preview?.type==='pdf'
  const scale=(v:number)=>{
    if(gestures.current)gestures.current.zoom(v)
    else {mark.zoom=clampZoom(v);setZoom(mark.zoom)}
  }
  function to(i:number){
    if (i<0||i>=count)return
    mark.x=mark.y=0;mark.page=i;setPage(i)
  }
  const message=issue==='too_large'?t('This file is too large to preview.','文件过大，无法预览。'):
    issue==='empty'?t('This file is empty.','这是一个空文件。'):
    issue==='locked'?t('This document requires a password.','文档需要密码。'):
    t('This file can’t be previewed here.','暂时无法预览此文件。')
  const saveButton=<button className="button save-as" title={t('Save as…','另存为…')} onClick={()=>void save()} disabled={busy}><Icon name="save" size={16}/><span>{t('Save as…','另存为…')}</span></button>
  return <section className="viewer" role="tabpanel" aria-label={file.name} {...pictures.events}>
    {pictures.menu}
    {kind!=='image'&&<div className="reader-bar">
      <div className="reader-name"><bdi>{file.name}</bdi><small>{source&&<><bdi>{source}</bdi> · </>}{bytes(file.size)}</small></div>
      {saveButton}
    </div>}
    {!issue&&count>1&&<div className="reader-pager">
      <button className="icon" disabled={!page} title={t('Previous','上一页')} onClick={()=>to(page-1)}><Icon name="previous"/></button>
      {doc?<select aria-label={t('Section','章节')} value={page} onChange={e=>to(+e.target.value)}>
        {doc.sections.map((s,i)=><option key={i} value={i}>{s.title||t('Page ','第 ')+(i+1)+t('',' 页')}</option>)}
      </select>:<span>{page+1} / {count}</span>}
      <button className="icon" disabled={page+1===count} title={t('Next','下一页')} onClick={()=>to(page+1)}><Icon name="next"/></button>
    </div>}
    {doc?.truncated&&<small className="cutoff">{t('Partial preview. Save the file to see all of it.','仅显示部分内容，另存为可查看完整文件。')}</small>}
      {zoomable && !issue && <div className="zoom">
        <button title={t('Zoom out','缩小')} disabled={zoom<=.25} onClick={()=>scale(zoom-.25)}><Icon name="zoomOut"/></button>
        <button title={t('Fit','适应窗口')} onClick={()=>scale(1)}>{zoom===1?t('Fit','适应窗口'):Math.round(zoom*100)+'%'}</button>
        <button title={t('Zoom in','放大')} disabled={zoom>=5} onClick={()=>scale(zoom+.25)}><Icon name="zoomIn"/></button>
        {kind==='image'&&<button title={t('Rotate','旋转')} onClick={()=>{mark.rotation=(rotation+90)%360;setRotation(mark.rotation)}}><Icon name="rotate"/></button>}
      </div>}
    <div className={'viewport '+(preview?.type||'')} ref={area} onScroll={e=>{mark.x=e.currentTarget.scrollLeft;mark.y=e.currentTarget.scrollTop}}>
      {issue ? <div className="center"><Icon name={symbol(kind)} size={42}/><h2>{message}</h2>
        <p>{t('Save a copy to open it with another app.','可另存后用其他应用打开。')}</p>
        {kind==='image'&&saveButton}
        <button className="button" onClick={()=>{mark.page=mark.x=mark.y=0;setPage(0);setIssue('')}}>{t('Try again','重试')}</button></div> :
        !preview ? <div className="center" role="status">{t('Opening…','正在打开…')}</div> :
        preview.type==='image'?<div className="image-fit">
          <img ref={photo} data-photo={file.id} tabIndex={0} alt={file.name} src={preview.url} onError={fail} draggable={false} style={{transform:'rotate('+rotation+'deg)'}}/>
        </div>:
        preview.type==='video'||preview.type==='audio'?<div className="media-fit">
          {preview.type==='audio'&&<><span className="record"><Icon name="music" size={60}/></span><bdi>{file.name}</bdi></>}
          <Playback audio={preview.type==='audio'} url={preview.url} mark={mark} fail={fail}/>
        </div>:
        preview.type==='pdf'?<PdfCanvas key={page} pdf={preview.pdf} page={page} zoom={zoom} fail={fail} restore={restore}/>:
        doc && <div className="paper">
          {preview.type==='binary'&&<h3>{t('Binary data · Hex view','二进制文件 · 十六进制')}</h3>}
          {doc.sections[page]&&<DocumentPage section={doc.sections[page]} type={preview.type}/>}
        </div>}
    </div>
  </section>
}
