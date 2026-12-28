import {Component,lazy,Suspense,useContext,useLayoutEffect,useRef,useState,type ReactNode} from 'react'
import {createPortal} from 'react-dom'
import {canCapture,screenRequest} from './api'
import {Icon} from './art'
import {Language,useT} from './language'
import type {Rect} from './capture/model'
import './screenshot.css'

const Editor=lazy(()=>import('./capture/Editor').then(m=>({default:m.Editor})))
type Frame={token:string,image:HTMLImageElement,windows:Rect[],signal:AbortSignal,dispose:()=>void}

// One native window owns the fullscreen slot, even across chat switches.
let restored=Promise.resolve()

class EditorBoundary extends Component<{children:ReactNode,failed:()=>void}> {
  state={failed:false}
  static getDerivedStateFromError(){return {failed:true}}
  componentDidCatch(){this.props.failed()}
  render(){return this.state.failed?null:this.props.children}
}

export function Screen({attach,disabled}:{attach:(image:File)=>void,disabled:boolean}){
  const [open,show]=useState(false)
  const t=useT()
  if(!canCapture())return null
  return <>
    <button type="button" className="icon screenshot" disabled={disabled||open} onClick={()=>show(true)} title={t('Take a screenshot','截图')}>
      <Icon name="capture" size={17}/>{t('Screenshot','截图')}
    </button>
    {open&&createPortal(<Session attach={attach} close={()=>show(false)}/>,document.body)}
  </>
}

function rectangles(header:string|null,image:HTMLImageElement){
  let input:unknown
  try {input=JSON.parse(header||'[]')} catch {return []}
  const rects:Rect[]=[]
  if(Array.isArray(input))for(const row of input.slice(0,80)){
    if(!Array.isArray(row)||row.length!==4||!row.every(Number.isSafeInteger))continue
    const [x,y,width,height]=row
    if(x>=0&&y>=0&&width>0&&height>0&&x+width<=image.naturalWidth&&y+height<=image.naturalHeight)
      rects.push({x,y,width,height})
  }
  return rects
}

function Session({attach,close}:{attach:(image:File)=>void,close:()=>void}){
  const ref=useRef<HTMLDialogElement>(null)
  const [frame,set]=useState<Frame>()
  const [problem,fail]=useState('')
  const [asking,ask]=useState(false)
  const [attempt,retry]=useState(0)
  const t=useT()
  const zh=useContext(Language)
  const access=useRef<AbortController|null>(null)
  useLayoutEffect(()=>{
    const el=ref.current!
    el.showModal()
    el.querySelector<HTMLElement>('.screen-wait')?.focus({preventScroll:true})
    return ()=>{access.current?.abort();el.close()}
  },[])
  useLayoutEffect(()=>{
    const ctl=new AbortController()
    const presentation=new AbortController()
    const {signal}=ctl
    let url=''
    const start=restored.then(()=>{
      signal.throwIfAborted()
      // Keep the response header readable if cancel races token issuance.
      return screenRequest('',AbortSignal.timeout(30000))
    })
    function dispose(){
      if(signal.aborted)return
      ctl.abort()
      if(url)URL.revokeObjectURL(url)
      // Even if cancellation raced the first response, a returned token
      // must be released. Keep the presentation stream until restore is
      // acknowledged so the next request cannot overtake a normal close.
      restored=start.then(async response=>{
        const token=response.headers.get('X-KiteHop-Capture')
        if(token)await screenRequest('close',AbortSignal.timeout(5000),token)
        if(!response.bodyUsed)await response.body?.cancel()
      }).catch(()=>{}).finally(()=>presentation.abort())
    }
    async function capture(){
      const response=await start
      signal.throwIfAborted()
      const token=response.headers.get('X-KiteHop-Capture')
      if(!token||response.headers.get('Content-Type')!=='image/png')throw Error('capture_unavailable')
      const blob=await response.blob()
      signal.throwIfAborted()
      const image=new Image()
      image.src=url=URL.createObjectURL(blob)
      await image.decode()
      signal.throwIfAborted()
      const {naturalWidth:w,naturalHeight:h}=image
      if(!w||!h||Math.max(w,h)>16384||w*h>64*1024*1024)throw Error('capture_size')
      const windows=rectangles(response.headers.get('X-KiteHop-Windows'),image)
      const stream=await screenRequest('present',presentation.signal,token)
      const reader=stream.body?.pipeThrough(new TextDecoderStream()).getReader()
      if(!reader)throw Error('capture_unavailable')
      const encoder=new TextEncoder()
      const check=(line:string)=>{
        if(line.length>2048||encoder.encode(line).length>2048)throw Error('capture_unavailable')
      }
      let ready=false,lines=''
      try{
        while(!signal.aborted){
          const chunk=await reader.read()
          if(signal.aborted)return
          if(chunk.done)throw Error('capture_expired')
          const rows=(lines+chunk.value).split('\n')
          lines=rows.pop()!
          check(lines)
          for(const line of rows){
            check(line)
            if(!line.trim())continue
            const event=JSON.parse(line)
            if(!ready&&event?.presented===true){
              ready=true
              set({image,windows,token,signal,dispose})
            }
          }
        }
      }finally{
        if(signal.aborted)await restored
        await reader.cancel().catch(()=>{})
      }
    }
    void capture().catch(err=>{
      if(signal.aborted)return
      set(undefined)
      fail(err?.message||'capture_unavailable')
      dispose()
    })
    return dispose
  },[attempt])

  async function permission(){
    if(access.current)return
    const ctl=access.current=new AbortController()
    ask(true)
    try{
      const signal=AbortSignal.any([ctl.signal,AbortSignal.timeout(60000)])
      const result=await (await screenRequest('permission',signal)).json()
      signal.throwIfAborted()
      if(result?.granted===true){fail('');retry(n=>n+1)}
      else fail(result?.granted===false?'denied':'capture_unavailable')
    }catch(err){
      if(!ctl.signal.aborted)fail(err instanceof Error&&err.message||'capture_unavailable')
    }finally{
      access.current=null
      if(!ctl.signal.aborted)ask(false)
    }
  }
  async function finish(action:'copy'|'save'|'attach',render:()=>Promise<Blob>){
    if(!frame||frame.signal.aborted)return
    const {signal,token}=frame
    const png=async()=>{
      signal.throwIfAborted()
      const blob=await render()
      signal.throwIfAborted()
      if(!blob.size||blob.type!=='image/png')throw Error('capture_unavailable')
      return blob
    }
    if(action==='copy'){
      if(!navigator.clipboard?.write||typeof ClipboardItem==='undefined'||ClipboardItem.supports?.('image/png')===false)throw Error('capture_unavailable')
      // Hand WebKit a promise before yielding user activation to PNG encoding.
      let started=false
      const data=Promise.resolve().then(()=>{
        if(!started)throw Error('capture_unavailable')
        return png()
      })
      void data.catch(()=>{}) // A rejected clipboard write may not consume it.
      const written=navigator.clipboard.write([new ClipboardItem({'image/png':data})])
      started=true
      await written
    }else{
      const blob=await png()
      if(signal.aborted)return
      if(action==='attach'){
        const timestamp=new Date().toISOString().slice(0,19).replace(/:/g,'-')
        ref.current?.close()
        attach(new File([blob],'KiteHop-'+timestamp+'.png',{type:'image/png'}))
      }else{
        const result=await (await screenRequest('save',signal,token,blob)).json()
        if(result?.saved===false)return
        if(result?.saved!==true)throw Error('capture_unavailable')
      }
    }
    if(!signal.aborted)close()
  }
  const note=problem==='capture_permission'||problem==='denied'?t('Allow screen recording for KiteHop in System Settings to take screenshots.','请在系统设置中允许 KiteHop 录制屏幕，以便截图。'):
    problem==='capture_fullscreen'?t('Exit full screen before taking a screenshot.','请先退出全屏，再截图。'):
    problem==='capture_busy'?t('Finish the previous screenshot or save first.','请先完成上一次截图或保存。'):
    problem==='capture_size'?t('This screen is too large to capture.','当前屏幕尺寸超出截图限制。'):
    problem==='capture_expired'?t('Screenshot session ended. Try again.','截图已结束，请重试。'):
    t('Unable to capture this screen.','暂时无法截取当前屏幕。')
  const wait=<div className="screen-wait" tabIndex={-1}>
    <Icon name="capture" size={32}/>
    <span role={problem?'alert':'status'}>{problem?note:t('Taking a screenshot…','正在截图…')}</span>
    {problem==='capture_permission'&&<button type="button" className="button primary" disabled={asking} onClick={()=>void permission()}>{t('Request access','请求权限')}</button>}
    <button type="button" className="button" onClick={close}>{t('Cancel','取消')}</button>
  </div>
  return <dialog ref={ref} className="screen-session" aria-label={t('Screenshot','截图')} onCancel={e=>{e.preventDefault();close()}}>
    {frame?<EditorBoundary failed={()=>{frame.dispose();set(undefined);fail('capture_unavailable')}}>
      <Suspense fallback={wait}>
        <Editor image={frame.image} windows={frame.windows} zh={zh} onCancel={close} onFinish={finish}/>
      </Suspense>
    </EditorBoundary>:wait}
  </dialog>
}
