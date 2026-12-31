import type {get,action} from './api'

type Setting = {available:boolean, enabled:boolean, problem:boolean}
type Snapshot = {setting?:Setting, saving?:boolean, error?:'load'|'save'}

function checked(data:unknown):Setting {
  const value=data as Partial<Setting> | null
  if(typeof value?.enabled!=='boolean'||typeof value.available!=='boolean'||typeof value.problem!=='boolean')
    throw Error('service')
  return {available:value.available,enabled:value.enabled,problem:value.problem}
}

// A local preference can finish saving while the user is on another page.
// Re-read it on return without allowing an older response to win.
export function localSwitch(api:{get:typeof get, action:typeof action}, path:'clipboard'|'capture-key') {
  const listeners=new Set<()=>void>()
  let snapshot:Snapshot={}
  let timer:ReturnType<typeof setTimeout>
  let reading:AbortController|undefined

  function publish(next:Snapshot) {
    snapshot=next
    for(const notify of listeners) notify()
  }
  function stopReading() {
    clearTimeout(timer)
    reading?.abort()
    reading=undefined
  }
  async function refresh() {
    if(!listeners.size||snapshot.saving||reading)return
    const owner=reading=new AbortController()
    const timeout=setTimeout(()=>owner.abort(),8000)
    try {
      const setting=checked(await api.get(path,owner.signal))
      if(owner.signal.aborted)throw Error('timeout')
      if(reading===owner)publish({setting,error:snapshot.error==='save'?'save':undefined})
    } catch {
      if(reading===owner)publish({error:'load'})
    } finally {
      clearTimeout(timeout)
      if(reading===owner){
        reading=undefined
        if(listeners.size&&snapshot.setting?.available!==false&&(path==='clipboard'||!snapshot.setting))timer=setTimeout(refresh,3000)
      }
    }
  }
  async function change(enabled:boolean) {
    if(!listeners.size||snapshot.saving||!snapshot.setting?.available||snapshot.setting.enabled===enabled)return
    stopReading()
    publish({setting:snapshot.setting,saving:true})
    const save=new AbortController()
    const timeout=setTimeout(()=>save.abort(),8000)
    try {
      const result=checked(await api.action(path,save.signal,{enabled}))
      if(!result.available||result.enabled!==enabled)throw Error('service')
      publish({setting:result})
    } catch {
      publish({error:'save'})
    } finally {
      clearTimeout(timeout)
    }
    if(listeners.size)void refresh()
    else snapshot={}
  }
  function subscribe(notify:()=>void) {
    listeners.add(notify)
    if(listeners.size===1)void refresh()
    return ()=>{
      listeners.delete(notify)
      if(!listeners.size){
        stopReading()
        if(!snapshot.saving)snapshot={}
      }
    }
  }
  return {subscribe,read:()=>snapshot,change}
}
