export type Bounds=[number,number,number,number]
export type Navigation=''|'back'|'forward'|'reload'|'stop'
export interface PanelInput {
  pages:string[]
  active:string
  url:string
  bounds:Bounds
  action:Navigation
}
export interface PanelStatus {
  url:string
  back:boolean
  forward:boolean
  loading:boolean
  error?:''|'failed'|'download'|'unavailable'
  close:boolean
}

export function hiddenPanel(pages:string[]):PanelInput{
  return {pages,active:'',url:'',bounds:[0,0,0,0],action:''}
}

// Native content occupies only the visible part of the viewport below
// the trusted toolbar. Round inward at the CSS pixel boundary.
export function panelBounds(rect:DOMRect,width:number,height:number):Bounds|undefined {
  const x=Math.max(0,Math.ceil(rect.left)),y=Math.max(0,Math.ceil(rect.top))
  const w=Math.min(width,Math.floor(rect.right))-x,h=Math.min(height,Math.floor(rect.bottom))-y
  if(w>0&&h>0&&y>0)return [x/width,y/height,w/width,h/height]
}

// Native content sits above the entire DOM, including menus rendered into
// document.body. Only remeasure when a cover actually appears or leaves.
const covers=['drawer-open','scrim','toast','drop-file','kh-shot','context-menu','screenshot-menu','calendar']
const overlays='dialog[open],[role="dialog"],[role="menu"],.'+covers.join(',.')
function hasCover(classes:string|null){
  return classes?.split(/\s+/).some(c=>covers.includes(c))
}
export function watchCovers(target:HTMLElement,update:()=>void){
  const check=()=>!!(target.closest('[inert]')||document.querySelector(overlays))
  let covered=check()
  const observer=new MutationObserver(records=>{
    if(records.every(r=>r.attributeName==='class'&&!hasCover(r.oldValue)&&!hasCover((r.target as Element).getAttribute('class'))))return
    const next=check()
    if(next===covered)return
    covered=next
    update()
  })
  observer.observe(document.body,{subtree:true,childList:true,attributes:true,attributeOldValue:true,
    attributeFilter:['open','inert','role','class']})
  return {get covered(){return covered},disconnect:()=>observer.disconnect()}
}

type Send=(input:PanelInput,signal:AbortSignal)=>Promise<PanelStatus>

// A new layout supersedes even a pending navigation read. Poll only after
// a reply, and never replay a navigation action during a poll or resize.
export function panelSync(send:Send,receive:(reply:PanelStatus)=>void){
  let timer:ReturnType<typeof setTimeout>|undefined
  let request:AbortController|undefined
  let last:PanelInput|undefined
  function cancel(){
    clearTimeout(timer)
    request?.abort()
    request=undefined
  }
  async function post(input:PanelInput,attempt=0){
    cancel()
    const ctl=request=new AbortController()
    timer=setTimeout(()=>ctl.abort(),input.active?5000:1200)
    let reply:PanelStatus
    try{
      reply=await send(input,ctl.signal)
      if(!input.active&&reply.error)throw Error(reply.error)
    }catch(error){
      if(request!==ctl)return
      clearTimeout(timer)
      const code=error instanceof Error?error.message:''
      if(!input.active){
        // The native lock already retires all views. Never resubmit a
        // superseded snapshot or retry after losing the session.
        const delay=[120,400,1000][attempt]
        if(delay&&!['lock_unavailable','stale','session'].includes(code)){
          timer=setTimeout(()=>void post(input,attempt+1),delay)
        }
        return
      }
      // A lock can outlive a visibility change. Resume the page after
      // unlock without replaying the operation that lost its authority.
      if(code==='lock_unavailable'){
        timer=setTimeout(()=>void post({...input,action:''}),1500)
        return
      }
      void post(hiddenPanel(input.pages))
      receive({url:'',back:false,forward:false,loading:false,close:false,error:'unavailable'})
      return
    }
    if(request!==ctl)return
    clearTimeout(timer)
    if(!input.active)return
    if(reply.error==='unavailable')void post(hiddenPanel(input.pages))
    if(!reply.close&&!reply.error){
      timer=setTimeout(()=>void post({...input,action:''}),reply.loading?300:900)
    }
    receive(reply)
  }
  return {
    update(input:PanelInput){
      if(!input.action&&last&&last.active===input.active&&last.url===input.url&&
        last.pages.join(',')===input.pages.join(',')&&last.bounds.every((v,i)=>v===input.bounds[i]))return
      last=input
      void post(input)
    },
    cancel,
  }
}
