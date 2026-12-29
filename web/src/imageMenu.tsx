import {useLayoutEffect,useRef,useState,type KeyboardEvent as Key,type MouseEvent as Mouse} from 'react'
import {createPortal} from 'react-dom'
import {Icon} from './art'
import {format,type Page} from './formats'
import {useT} from './language'
import {useAPI} from './live'
import {imageURL} from './reader'

type Photo=Omit<Page,'mark'> & {rotation?:number,signal?:AbortSignal}
type Selection={id:string,device:string,origin:HTMLElement,x:number,y:number}
interface Options {
  lookup:(id:string)=>Photo|undefined
  notify:(message:string)=>void
  save:(id:string)=>void
  remove?:(id:string)=>void
  busy:boolean
}

// Always copy the full raster, never the thumbnail's CSS crop or zoom.
async function render(api:ReturnType<typeof useAPI>,file:Photo,origin:HTMLElement,signal:AbortSignal) {
  let image=origin instanceof HTMLImageElement?origin:origin.querySelector('img')
  if(!image?.complete||!image.naturalWidth){
    image=new Image()
    image.src=await imageURL(api,file,signal)
    await image.decode()
  }
  signal.throwIfAborted()
  const {naturalWidth:w,naturalHeight:h}=image
  if(!w||!h||w*h>24_000_000)throw Error('size')
  const rotation=file.rotation||0
  const canvas=document.createElement('canvas')
  canvas.width=rotation%180?h:w
  canvas.height=rotation%180?w:h
  try{
    const ctx=canvas.getContext('2d')
    if(!ctx)throw Error('canvas')
    ctx.translate(canvas.width/2,canvas.height/2)
    ctx.rotate(rotation*Math.PI/180)
    ctx.drawImage(image,-w/2,-h/2)
    const png=await new Promise<Blob|null>(resolve=>canvas.toBlob(resolve,'image/png'))
    signal.throwIfAborted()
    if(!png)throw Error('invalid')
    return png
  }finally{canvas.width=canvas.height=0}
}

export function useImageMenu({lookup,notify,save,remove,busy}:Options){
  const api=useAPI(),t=useT()
  const [selection,set]=useState<Selection>()
  const [copying,setCopying]=useState<Selection>()
  const task=useRef<AbortController|null>(null)
  const popup=useRef<HTMLDivElement>(null)
  function valid(entry:Selection){
    const file=lookup(entry.id)
    return file?.device===entry.device&&!file.signal?.aborted&&entry.origin.isConnected&&!entry.origin.closest('[inert]')
  }
  useLayoutEffect(()=>{
    if(selection&&!valid(selection))set(undefined)
    if(copying&&!valid(copying))task.current?.abort()
  })
  useLayoutEffect(()=>()=>task.current?.abort(),[])
  useLayoutEffect(()=>{
    const el=popup.current
    if(!el||!selection)return
    const x=Math.max(6,Math.min(selection.x,innerWidth-el.offsetWidth-6))
    const y=Math.max(6,Math.min(selection.y,innerHeight-el.offsetHeight-6))
    el.style.left=x+'px'
    el.style.top=y+'px'
    el.querySelector('button')?.focus({preventScroll:true})
    const close=()=>set(undefined)
    const outside=(event:Event)=>{if(!el.contains(event.target as Node))close()}
    const ctl=new AbortController()
    const opts={capture:true,signal:ctl.signal}
    document.addEventListener('pointerdown',outside,opts)
    document.addEventListener('focusin',outside,opts)
    // New touches already dismiss via pointerdown. Ignore the original
    // long press and queued layout scrolls, but dismiss on any wheel input.
    document.addEventListener('wheel',close,{...opts,passive:true})
    window.addEventListener('resize',close,opts)
    // Ignore button blur as focus moves between menu items.
    window.addEventListener('blur',close,{signal:ctl.signal})
    return ()=>ctl.abort()
  },[selection])

  async function copy(entry:Selection,file:Photo){
    if(task.current)return
    const ctrl=task.current=new AbortController()
    const signal=file.signal?AbortSignal.any([ctrl.signal,file.signal]):ctrl.signal
    setCopying(entry)
    try{
      if(!navigator.clipboard?.write||typeof ClipboardItem==='undefined')throw Error('clipboard')
      // WebKit needs the write in the click itself, even for a slow decode.
      const png=render(api,file,entry.origin,signal)
      void png.catch(()=>{})
      await navigator.clipboard.write([new ClipboardItem({'image/png':png})])
      if(!signal.aborted)notify(t('Image copied','图片已复制'))
    }catch{
      if(!signal.aborted)notify(t('Could not copy this image. Try Save as.','无法复制此图片，请尝试另存为。'))
    }finally{
      ctrl.abort()
      task.current=null
      setCopying(undefined)
    }
  }
  function open(event:Mouse|Key){
    if(!(event.target instanceof Element))return
    const origin=event.target.closest<HTMLElement>('[data-photo]')
    const id=origin?.dataset.photo
    const file=id&&lookup(id)
    if(!origin||!file||file.signal?.aborted||format(file.name)!=='image')return
    event.preventDefault()
    event.stopPropagation()
    const rect=origin.getBoundingClientRect()
    const mouse='clientX' in event && Number.isFinite(event.clientX) && Number.isFinite(event.clientY) &&
      (event.clientX!==0||event.clientY!==0)
    set({origin,id:file.id,device:file.device,x:mouse?event.clientX:rect.left+rect.width/2,y:mouse?event.clientY:rect.top+rect.height/2})
  }
  const events={
    onContextMenu:open,
    onKeyDown:(e:Key)=>{if(e.key==='ContextMenu'||(e.shiftKey&&e.key==='F10'))open(e)}
  }
  function choose(action:'copy'|'save'|'delete'|'cancel'){
    if((action==='copy'&&copying)||((action==='save'||action==='delete')&&busy))return
    set(undefined)
    if(!selection||!valid(selection))return
    const file=lookup(selection.id)!
    selection.origin.focus({preventScroll:true})
    if(action==='copy')void copy(selection,file)
    if(action==='save')save(selection.id)
    if(action==='delete')remove?.(selection.id)
  }
  const menu=selection&&createPortal(<div className="image-menu" role="menu" aria-label={t('Image actions','图片操作')} ref={popup}
    onContextMenu={e=>e.preventDefault()}
    onKeyDown={e=>{
      if(e.key==='Escape'||e.key==='Tab'){
        e.stopPropagation()
        if(e.key==='Escape')e.preventDefault()
        choose('cancel')
        return
      }
      if(!['Home','End','ArrowUp','ArrowDown'].includes(e.key))return
      e.preventDefault()
      const buttons=Array.from(e.currentTarget.querySelectorAll('button'))
      const index=buttons.indexOf(document.activeElement as HTMLButtonElement)
      buttons[e.key==='Home'?0:e.key==='End'?buttons.length-1:(index+(e.key==='ArrowUp'?-1:1)+buttons.length)%buttons.length]?.focus()
    }}>
    <button role="menuitem" tabIndex={-1} aria-disabled={!!copying} onClick={()=>choose('copy')}><Icon name="copy" size={16}/>{t('Copy image','复制图片')}</button>
    <button role="menuitem" tabIndex={-1} aria-disabled={busy} onClick={()=>choose('save')}><Icon name="save" size={16}/>{t('Save as…','另存为…')}</button>
    {remove&&<><div role="separator"/>
      <button role="menuitem" tabIndex={-1} aria-disabled={busy} className="danger" onClick={()=>choose('delete')}><Icon name="trash" size={16}/>{t('Delete','删除')}</button></>}
  </div>,document.body)
  function copyFrom(id:string,origin:HTMLElement){
    const file=lookup(id)
    if(!file||format(file.name)!=='image')return
    const entry={id,device:file.device,origin,x:0,y:0}
    if(valid(entry))void copy(entry,file)
  }
  return {events,menu,copyFrom,copying:!!copying}
}
