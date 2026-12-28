// The loopback page gets Wails' core bridge after navigation, but not the
// bundled drag handler. Resolve the bridge at gesture time, never at import.
type MacBridge = {
  environment?: { OS?: string }
  invoke?: (message: 'wails:drag') => void
}

type CaptionAction = 'minimize' | 'maximize' | 'close'
type WebView = {postMessage:(message:string)=>void}

function webview() {
  if (window.top !== window || !document.documentElement.classList.contains('windows')) return
  return (window as Window & {chrome?:{webview?:WebView}}).chrome?.webview
}

export function caption(action:CaptionAction) {
  webview()?.postMessage('kitehop:'+action)
}

function bridge() {
  const host = webview()
  if (host) return {invoke:(message:string)=>host.postMessage(message)}
  if (!document.documentElement.classList.contains('mac')) return
  const runtime = (window as Window & {_wails?: MacBridge})._wails
  return runtime?.environment?.OS === 'darwin' && typeof runtime.invoke === 'function' ? runtime : undefined
}

function dragArea(event: MouseEvent) {
  const target = event.target
  if (!(target instanceof Element) || target.closest('button,input,select,textarea,a,label,summary,[contenteditable],[draggable=true],[role=button],[role=tab],[role=link],[role=menuitem],[role=slider],[role=switch],[role=checkbox],[role=combobox],.tab,[inert]')) return
  if (target.closest('.brand,.top,.reader-bar,.sidebar-head') || target.matches('.tab-row')) return target
  if (!target.matches('main,.tabstrip,.boot')) return
  // Leave scrollbars alone, including when macOS always shows them.
  const rect=target.getBoundingClientRect()
  const x=event.clientX-rect.left-target.clientLeft
  const y=event.clientY-rect.top-target.clientTop
  if (x<0 || x>=target.clientWidth || y<0 || y>=target.clientHeight) return
  if (target.matches('.boot')) return event.clientY<44 ? target : undefined
  if (target.matches('main')) {
    const padding=parseFloat(window.getComputedStyle(target).paddingTop)
    if (!Number.isFinite(padding) || y>=padding || event.clientY>=padding) return
  }
  return target
}

export function installWindowDrag(signal: AbortSignal) {
  if (window.top !== window || (!document.documentElement.classList.contains('mac') && !webview())) return
  if (webview()) window.addEventListener('dblclick', event => {
    if (event.isTrusted && !event.defaultPrevented && event.button===0 && !event.ctrlKey &&
        !document.querySelector('dialog[open]') && dragArea(event)) caption('maximize')
  }, {signal})
  let origin:{target:Element,x:number,y:number}|undefined
  const clear = () => { origin = undefined }
  window.addEventListener('mousedown', event => {
    clear()
    if (!event.isTrusted || event.defaultPrevented || event.button !== 0 || event.buttons !== 1 ||
        event.detail !== 1 || event.ctrlKey || !bridge() || document.querySelector('dialog[open]')) return
    const target=dragArea(event)
    if (target) {
      origin={target,x:event.clientX,y:event.clientY}
      event.preventDefault()
    }
  }, {signal})
  window.addEventListener('mousemove', event => {
    if (!origin) return
    const {target,x,y}=origin
    if (!event.isTrusted || event.defaultPrevented || event.buttons!==1 || !target.isConnected ||
        target.closest('[inert]') || document.querySelector('dialog[open]')) return clear()
    if (Math.hypot(event.clientX-x,event.clientY-y)<2) return
    clear()
    bridge()?.invoke?.('wails:drag')
  }, {signal})
  window.addEventListener('mouseup', clear, {signal, capture:true})
  window.addEventListener('blur', clear, {signal})
  document.addEventListener('mouseleave', event=>{if(event.buttons!==1)clear()}, {signal})
}
