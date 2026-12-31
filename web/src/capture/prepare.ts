// Give the WebView a chance to paint the conversation without the options
// menu. Do this before the native host hides the window and may suspend RAF.
export function prepareCapture<T>(editor:Promise<T>, signal:AbortSignal) {
  return new Promise<T>((resolve,reject)=>{
    let frame=0
    const timeout=setTimeout(()=>fail(Error('capture_unavailable')),5000)
    const clear=()=>{
      clearTimeout(timeout)
      cancelAnimationFrame(frame)
      signal.removeEventListener('abort',cancel)
    }
    const fail=(error:unknown)=>{clear();reject(error)}
    const cancel=()=>fail(signal.reason)
    signal.addEventListener('abort',cancel,{once:true})
    const painted=new Promise<void>(done=>{
      frame=requestAnimationFrame(()=>{frame=requestAnimationFrame(()=>done())})
    })
    Promise.all([editor,painted]).then(([module])=>{clear();resolve(module)},fail)
    if(signal.aborted)cancel()
  })
}
