import type {get,action} from './api'

type Setting = {available:boolean, enabled:boolean, problem:boolean}
type Snapshot = {setting?:Setting, saving?:boolean, error?:'load'|'save'}

function checked(data:unknown):Setting {
  const value=data as Partial<Setting> | null
  if(typeof value?.enabled!=='boolean'||typeof value.available!=='boolean'||typeof value.problem!=='boolean')
    throw Error('service')
  return {available:value.available,enabled:value.enabled,problem:value.problem}
}

// The shortcut and Settings share one installation-wide preference. Only
// observe its status while a control is mounted. An explicit save survives
// navigation, and no delayed read can change the result of a newer save.
export function clipboardSetting(api:{get:typeof get, action:typeof action}) {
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
      const setting=checked(await api.get('clipboard',owner.signal))
      if(owner.signal.aborted)throw Error('timeout')
      if(reading===owner)publish({setting,error:snapshot.error==='save'?'save':undefined})
    } catch {
      if(reading===owner)publish({error:'load'})
    } finally {
      clearTimeout(timeout)
      if(reading===owner){
        reading=undefined
        if(listeners.size&&snapshot.setting?.available!==false)timer=setTimeout(refresh,3000)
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
      const result=checked(await api.action('clipboard',save.signal,{enabled}))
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
