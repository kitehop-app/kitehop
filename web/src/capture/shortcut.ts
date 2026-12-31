export function shortcutLabel(mac:boolean) {
  return mac?'⌘⇧X':'Ctrl+Shift+X'
}

export function isCaptureKey(e:KeyboardEvent,mac:boolean) {
  return e.isTrusted && !e.defaultPrevented && !e.isComposing && e.keyCode!==229 &&
    !e.altKey && e.shiftKey && e.metaKey===mac && e.ctrlKey!==mac &&
    (e.key.toLowerCase()==='x'||(e.code==='KeyX'&&!/^[a-z]$/i.test(e.key)))
}

// One press can arrive through both the OS and the focused WebView.
// Compare press times, not response times: a slow reply must not reopen
// the editor after the user has already dismissed it.
export function captureTrigger(start:()=>void) {
  let last=0
  return (at:unknown)=>{
    const now=Date.now()
    if(typeof at!=='number'||!Number.isSafeInteger(at)||at<=0||at>now+16||now-at>=3000||at-last<500)return
    last=at
    start()
  }
}

// Chat navigation remounts the listener in the same document.
const announced=new WeakSet<Window>()

// Loopback pages have the core WebView bridge but do not import the Wails
// runtime bundle. Bind the wakeup listener first, then let the native
// window drain ExecJS. WebKit can inject the bridge after React mounts.
export function readyForShortcuts(signal:AbortSignal) {
  const host=window as Window & {
    _wails?:{invoke?:(message:string)=>void}
    chrome?:{webview?:{postMessage:(message:string)=>void}}
  }
  const message='wails:runtime:ready'
  const ready=()=>{
    if(signal.aborted||announced.has(host))return
    if(typeof host._wails?.invoke==='function')host._wails.invoke(message)
    else if(typeof host.chrome?.webview?.postMessage==='function')host.chrome.webview.postMessage(message)
    else {
      if(document.readyState!=='complete')window.addEventListener('load',ready,{once:true,signal})
      else if(++attempts<=40)setTimeout(ready,75)
      return
    }
    announced.add(host)
  }
  let attempts=0
  ready()
}
