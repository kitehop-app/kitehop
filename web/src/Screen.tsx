import {Component,useId,useContext,useLayoutEffect,useRef,useState,type ReactNode} from 'react'
import {createPortal} from 'react-dom'
import {captureTrigger,isCaptureKey,shortcutLabel,readyForShortcuts} from './capture/shortcut'
import {canCapture,hasCaptureKey,screenRequest} from './api'
import {Icon} from './art'
import {Language,useT} from './language'
import type {Rect} from './capture/model'
import {prepareCapture} from './capture/prepare'
import './screenshot.css'

type Frame={Editor:typeof import('./capture/Editor').Editor,token:string,image:HTMLImageElement,windows:Rect[],signal:AbortSignal,dispose:()=>void}

// One native window owns the fullscreen slot, even across chat switches.
let restored=Promise.resolve()

class EditorBoundary extends Component<{children:ReactNode,failed:()=>void}> {
  state={failed:false}
  static getDerivedStateFromError(){return {failed:true}}
  componentDidCatch(){this.props.failed()}
  render(){return this.state.failed?null:this.props.children}
}

type Mode='exclude'|'include'

export const isMac=()=>document.documentElement.classList.contains('mac')

// Keep copy and save available outside a writable conversation. Only a
// live composer may receive an attachment, never a hidden or future chat.
export function CaptureShortcuts({active}:{active:boolean}) {
  const [standalone,open]=useState(false)
  useLayoutEffect(()=>{
    // A feed failure should stop new triggers without discarding an
    // independent editor that is already open.
    if(!active||!canCapture())return
    const lifetime=new AbortController()
    const trigger=captureTrigger(()=>{
      if(document.querySelector('dialog[open]'))return
      const button=document.querySelector<HTMLButtonElement>('button.screenshot')
      if(button&&!button.disabled&&!button.closest('[inert]'))button.click()
      else open(true)
    })
    const key=(event:KeyboardEvent)=>{
      if(!isCaptureKey(event,isMac()))return
      event.preventDefault()
      if(!event.repeat)trigger(Date.now())
    }
    const wake=async()=>{
      // A notification is only a wakeup. Ask this native window for the
      // single-use event, including when reopening from the tray.
      const request=new AbortController()
      const abort=()=>request.abort()
      lifetime.signal.addEventListener('abort',abort,{once:true})
      const timer=setTimeout(abort,3000)
      try {
        const {signal}=request
        const reply=await (await screenRequest('shortcut',signal)).json()
        if(!signal.aborted)trigger(reply.at)
      } catch { /* A closing or locked window discards the request. */ }
      finally {
        clearTimeout(timer)
        lifetime.signal.removeEventListener('abort',abort)
      }
    }
    document.addEventListener('keydown',key,{signal:lifetime.signal})
    if(hasCaptureKey()){
      window.addEventListener('kitehop:capture',wake,{signal:lifetime.signal})
      readyForShortcuts(lifetime.signal)
      void wake()
    }
    return ()=>lifetime.abort()
  },[active])
  return standalone&&createPortal(<Session mode="exclude" close={()=>open(false)}/>,document.body)
}

export function Screen({attach,disabled}:{attach:(image:File)=>void,disabled:boolean}){
  const [mode,start]=useState<Mode>()
  const [menu,show]=useState<'first'|'last'>()
  const group=useRef<HTMLDivElement>(null)
  const arrow=useRef<HTMLButtonElement>(null)
  const popup=useRef<HTMLDivElement>(null)
  const menuID=useId()
  const t=useT()
  const shortcut=shortcutLabel(isMac())
  const label=t('Screenshot options','截图选项')
  useLayoutEffect(()=>{
    if(!menu)return
    if(disabled){show(undefined);return}
    const item=menu==='first'?popup.current?.firstElementChild:popup.current?.lastElementChild
    if(item instanceof HTMLButtonElement)item.focus({preventScroll:true})
    function outside(e:Event){
      if(!group.current?.contains(e.target as Node))show(undefined)
    }
    const dismiss=()=>show(undefined)
    document.addEventListener('pointerdown',outside,true)
    document.addEventListener('focusin',outside,true)
    window.addEventListener('blur',dismiss)
    return ()=>{
      document.removeEventListener('pointerdown',outside,true)
      document.removeEventListener('focusin',outside,true)
      window.removeEventListener('blur',dismiss)
    }
  },[menu,disabled])
  if(!canCapture())return null
  function choose(next:Mode){
    if(disabled||mode)return
    if(menu)arrow.current?.focus({preventScroll:true})
    show(undefined)
    start(next)
  }
  return <>
    <div className="screenshot-group" ref={group} onKeyDown={e=>{
      if(!menu||e.nativeEvent.isComposing)return
      if(e.key==='Escape'){
        e.preventDefault()
        e.stopPropagation()
        show(undefined)
        arrow.current?.focus({preventScroll:true})
      }
    }}>
      <button type="button" className="icon screenshot" disabled={disabled} onClick={()=>choose('exclude')} aria-label={t('Take a screenshot','截图')} aria-keyshortcuts={isMac()?'Meta+Shift+X':'Control+Shift+X'}
        title={t('Take a screenshot','截图')+' · '+shortcut}>
        <Icon name="scissors" size={21}/>
      </button>
      <button ref={arrow} type="button" className="icon screenshot-options" title={label} aria-haspopup="menu"
        aria-expanded={!!menu} aria-controls={menu?menuID:undefined} disabled={disabled}
        onClick={()=>show(menu?undefined:'first')} onKeyDown={e=>{
          if(e.key==='ArrowDown'||e.key==='ArrowUp'){
            e.preventDefault()
            show(e.key==='ArrowDown'?'first':'last')
          }
        }}><Icon name="caret" size={14}/></button>
      {menu&&!disabled&&<div id={menuID} ref={popup} className="screenshot-menu" role="menu" aria-label={label}
        onKeyDown={e=>{
          if(e.key==='Tab'){show(undefined);return}
          const entries=e.currentTarget.children
          if(!['Home','End','ArrowUp','ArrowDown'].includes(e.key))return
          e.preventDefault()
          const first=e.key==='Home'||(e.key!=='End'&&e.target!==entries[0])
          const target=entries[first?0:1]
          if(target instanceof HTMLButtonElement)target.focus()
        }}>
        <button type="button" role="menuitem" tabIndex={-1} onClick={()=>choose('exclude')}>
          <Icon name="scissors" size={17}/>{t('Exclude KiteHop','不包含 KiteHop')}<kbd>{shortcut}</kbd>
        </button>
        <button type="button" role="menuitem" tabIndex={-1} onClick={()=>choose('include')}>
          <Icon name="panel" size={17}/>{t('Include KiteHop this time','本次包含 KiteHop')}
        </button>
      </div>}
    </div>
    {mode&&createPortal(<Session mode={mode} attach={attach} close={()=>start(undefined)}/>,document.body)}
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

function Session({mode,attach,close}:{mode:Mode,attach?:(image:File)=>void,close:()=>void}){
  const ref=useRef<HTMLDialogElement>(null)
  const stage=useRef<HTMLDivElement>(null)
  const errorBox=useRef<HTMLDivElement>(null)
  const [frame,set]=useState<Frame>()
  const [problem,fail]=useState('')
  const [asking,ask]=useState(false)
  const [attempt,retry]=useState(0)
  const t=useT()
  const zh=useContext(Language)
  const access=useRef<AbortController|null>(null)
  const guideRequested=useRef(false)
  function dismissGuide(){
    if(!guideRequested.current)return
    guideRequested.current=false
    const dismiss=screenRequest('dismiss',AbortSignal.timeout(3000)).catch(()=>{})
    restored=Promise.all([restored,dismiss]).then(()=>{})
  }
  useLayoutEffect(()=>{
    const el=ref.current!
    el.showModal()
    return ()=>{access.current?.abort();dismissGuide();el.close()}
  },[])
  useLayoutEffect(()=>{
    const ctl=new AbortController()
    const presentation=new AbortController()
    const {signal}=ctl
    let url=''
    // Includes any previous session teardown, image decoding and the
    // presentation handshake. A missing acknowledgement must not trap input.
    const deadline=window.setTimeout(()=>{
      fail('capture_expired')
      dispose()
    },30000)
    const start=restored.then(async()=>{
      signal.throwIfAborted()
      const {Editor}=await prepareCapture(import('./capture/Editor'),signal)
      signal.throwIfAborted()
      // Keep the response header readable if cancel races token issuance.
      const response=await screenRequest(mode==='include'?'with-app':'',AbortSignal.timeout(30000))
      return {response,Editor}
    })
    function dispose(){
      if(signal.aborted)return
      window.clearTimeout(deadline)
      ctl.abort()
      if(url)URL.revokeObjectURL(url)
      // Even if cancellation raced the first response, a returned token
      // must be released. Keep the presentation stream until restore is
      // acknowledged so the next request cannot overtake a normal close.
      restored=start.then(async ({response})=>{
        const token=response.headers.get('X-KiteHop-Capture')
        if(token)await screenRequest('close',AbortSignal.timeout(5000),token)
        if(!response.bodyUsed)await response.body?.cancel()
      }).catch(()=>{}).finally(()=>presentation.abort())
    }
    async function capture(){
      const {response,Editor}=await start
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
      // Keep the decoded image behind the native resize until the first
      // editor frame. A hidden WebView may not receive animation frames.
      image.alt=''
      stage.current?.replaceChildren(image)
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
              window.clearTimeout(deadline)
              set({Editor,image,windows,token,signal,dispose})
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
  },[attempt,mode])

  async function permission(){
    if(access.current)return
    const ctl=access.current=new AbortController()
    ask(true)
    try{
      const signal=AbortSignal.any([ctl.signal,AbortSignal.timeout(60000)])
      await restored
      signal.throwIfAborted()
      guideRequested.current=true
      const result=await (await screenRequest('permission',signal)).json()
      signal.throwIfAborted()
      // The Settings window can still be in front. Never capture it just
      // because the OS indicated that access was granted.
      fail(result?.granted===true?'allowed':result?.granted===false?'settings':'capture_unavailable')
    }catch(err){
      if(!ctl.signal.aborted){
        dismissGuide()
        fail(err instanceof Error&&err.message==='capture_busy'?'capture_busy':'settings_failed')
      }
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
        if(!attach)throw Error('capture_unavailable')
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
  const permissionPage=problem==='capture_permission'||problem==='settings'||problem==='settings_failed'||problem==='allowed'
  const followUp=problem!=='capture_permission'||attempt>0
  const primary=useRef<HTMLButtonElement>(null)
  useLayoutEffect(()=>{
    if(permissionPage&&!asking)primary.current?.focus({preventScroll:true})
  },[permissionPage,asking,problem])
  const settings=t('Open System Settings','打开系统设置')
  const guide=<>
    <header>
      <div className="permission-icon"><Icon name={problem==='allowed'?'check':'capture'} size={24}/></div>
      <h2>{problem==='allowed'?t('Ready to take a screenshot','可以截图了'):t('Allow screenshots','允许 KiteHop 截图')}</h2>
    </header>
    <div role="status">
      {problem==='allowed'?<p>{t('Bring what you want to capture into view, then continue.','准备好要截取的画面，再点「继续截图」。')}</p>:
        <>
          {problem==='settings_failed'&&<p className="permission-warning">{t('Couldn’t open the permission page. Try again or follow these steps in System Settings.','未能打开权限页。可以重试，或按下面的路径手动设置。')}</p>}
          {!followUp&&<p>{t('macOS requires screen recording access for screenshots. KiteHop takes a single image when you ask and never records audio.','macOS 要求先开启录屏权限。KiteHop 只在你主动截图时截取一张图片，不会录音。')}</p>}
          <p>{t('In Privacy & Security → Screen & System Audio Recording, turn on ','在「隐私与安全」→「录屏与系统录音」里，打开 ')}<strong>KiteHop</strong>{t('.',' 旁的开关。')}</p>
          {followUp&&<p>{t('If KiteHop is missing, click + to add it. If macOS asks you to quit and reopen KiteHop, do that before trying again.','列表里没有 KiteHop？点「＋」添加应用。如果系统提示退出并重新打开，请重开 KiteHop 后再试。')}</p>}
          {attempt>0&&problem==='capture_permission'&&<p className="permission-warning">{t('KiteHop still can’t capture your screen. If the switch is already on, quit and reopen KiteHop. If that doesn’t help, remove only KiteHop with − and add it again with + from your Applications folder (~/Applications).','KiteHop 仍无法截图。如果开关已打开，请从托盘退出并重新打开 KiteHop。若仍无效，在列表中选中 KiteHop，点「−」移除该项，再点「＋」从个人应用程序文件夹（~/Applications）重新添加。')}</p>}
        </>}
    </div>
    <footer>
      <button type="button" className="quiet" onClick={close}>{t('Cancel','取消')}</button>
      {followUp&&problem!=='allowed'&&<button type="button" className="button" disabled={asking} onClick={()=>void permission()}>{settings}</button>}
      <button type="button" ref={primary} className="button primary" disabled={asking} onClick={()=>{
        if(followUp){dismissGuide();fail('');retry(n=>n+1)}else void permission()
      }}>{followUp?t('Continue screenshot','继续截图'):settings}</button>
    </footer>
  </>
  const note=problem==='capture_fullscreen'?t('Exit full screen before taking a screenshot.','请先退出全屏，再截图。'):
    problem==='capture_busy'?t('Finish the previous screenshot or save first.','请先完成上一次截图或保存。'):
    problem==='capture_size'?t('This screen is too large to capture.','当前屏幕尺寸超出截图限制。'):
    problem==='capture_expired'?t('Screenshot session ended. Try again.','截图已结束，请重试。'):
    t('Unable to capture this screen.','暂时无法截取当前屏幕。')
  const error=<div ref={errorBox} className="screen-wait" tabIndex={-1}>
    <div className="permission-icon"><Icon name="capture" size={23}/></div>
    <span role="alert">{note}</span>
    <footer>
      <button type="button" className="button" onClick={close}>{t('Close','关闭')}</button>
      {problem!=='capture_fullscreen'&&problem!=='capture_size'&&<button type="button" className="button primary"
        onClick={()=>{fail('');retry(n=>n+1)}}>{t('Try again','重新截图')}</button>}
    </footer>
  </div>
  const staging=!frame&&!problem
  useLayoutEffect(()=>{
    if(staging)stage.current?.focus({preventScroll:true})
    else errorBox.current?.focus({preventScroll:true})
  },[staging,problem])
  return <dialog ref={ref} className={permissionPage?'screen-permission':problem?'screen-failure':'screen-session'+(staging?' staging':'')} aria-label={t('Screenshot','截图')}
    aria-busy={staging} onCancel={e=>{e.preventDefault();close()}}
    onKeyDown={e=>{
      if(staging && e.key==='Escape' && !e.nativeEvent.isComposing){
        e.preventDefault()
        e.stopPropagation()
        close()
      }
    }}>
    {frame?<EditorBoundary failed={()=>{frame.dispose();set(undefined);fail('capture_unavailable')}}>
      <frame.Editor image={frame.image} windows={frame.windows} zh={zh} canAttach={!!attach} onCancel={close} onFinish={finish}/>
    </EditorBoundary>:permissionPage?guide:problem?error:<div ref={stage} tabIndex={-1} className="shot-stage"/>}
  </dialog>
}
