import {useLayoutEffect,useRef,type ReactNode} from 'react'
import {createPortal} from 'react-dom'

export interface MenuAnchor { origin:HTMLElement,x:number,y:number }

export function ActionMenu({selection,label,children,close,cancel,className=''}:{
  selection:MenuAnchor,label:string,children:ReactNode,close:(value:undefined)=>void,cancel:()=>void,className?:string
}){
  const popup=useRef<HTMLDivElement>(null)
  useLayoutEffect(()=>{
    const el=popup.current
    if(!el)return
    const x=Math.max(6,Math.min(selection.x,innerWidth-el.offsetWidth-6))
    const y=Math.max(6,Math.min(selection.y,innerHeight-el.offsetHeight-6))
    el.style.left=x+'px'
    el.style.top=y+'px'
    el.querySelector('button')?.focus({preventScroll:true})
    const dismiss=()=>close(undefined)
    const outside=(event:Event)=>{
      const target=event.target as Node
      // Let an expanded trigger toggle itself on click, after pointerdown.
      if(selection.origin.matches('[aria-expanded=true]')&&selection.origin.contains(target))return
      if(!el.contains(target))dismiss()
    }
    const ctl=new AbortController()
    const opts={capture:true,signal:ctl.signal}
    document.addEventListener('pointerdown',outside,opts)
    document.addEventListener('focusin',outside,opts)
    // New touches already dismiss via pointerdown. Ignore the original
    // long press and queued layout scrolls, but dismiss on any wheel input.
    document.addEventListener('wheel',dismiss,{...opts,passive:true})
    window.addEventListener('resize',dismiss,opts)
    // Ignore button blur as focus moves between menu items.
    window.addEventListener('blur',dismiss,{signal:ctl.signal})
    return ()=>ctl.abort()
  },[selection,close])

  return createPortal(<div className={'context-menu '+className} role="menu" aria-label={label} ref={popup}
    onContextMenu={e=>e.preventDefault()}
    onKeyDown={e=>{
      if(e.key==='Escape'||e.key==='Tab'){
        e.stopPropagation()
        if(e.key==='Escape')e.preventDefault()
        cancel()
        return
      }
      if(!['Home','End','ArrowUp','ArrowDown'].includes(e.key))return
      e.preventDefault()
      const buttons=Array.from(e.currentTarget.querySelectorAll('button'))
      const index=buttons.indexOf(document.activeElement as HTMLButtonElement)
      buttons[e.key==='Home'?0:e.key==='End'?buttons.length-1:(index+(e.key==='ArrowUp'?-1:1)+buttons.length)%buttons.length]?.focus()
    }}>
    {children}
  </div>,document.body)
}
