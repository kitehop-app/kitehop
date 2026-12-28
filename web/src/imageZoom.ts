import type {Page} from './formats'

type Point={x:number,y:number}
type Gesture=Event & {scale:number,clientX:number,clientY:number}

export function imageFrame(vw:number,vh:number,w:number,h:number,rotation:number,zoom:number) {
  const sideways=rotation%180!==0
  const [width,height]=sideways?[h,w]:[w,h]
  const fit=Math.min(1,Math.max(1,vw-36)/width,Math.max(1,vh-36)/height)
  // Keep the fit margins when enlarged. Small images must grow too.
  const extra=fit*Math.max(0,zoom-1)
  return {width:w*fit*zoom,height:h*fit*zoom,stageWidth:vw+width*extra,stageHeight:vh+height*extra}
}

export function clampZoom(value:number){
  return Math.min(5,Math.max(.25,value))
}

export function imageZoom(view:HTMLElement,image:HTMLImageElement,mark:Page['mark'],update:(value:number)=>void){
  const stage=image.parentElement!
  const ctrl=new AbortController()
  const options={passive:false,signal:ctrl.signal}
  const center=():Point=>{
    const r=view.getBoundingClientRect()
    return {x:r.left+view.clientWidth/2,y:r.top+view.clientHeight/2}
  }
  function layout(){
    const {naturalWidth:w,naturalHeight:h}=image
    if(!w||!h||!view.clientWidth||!view.clientHeight)return
    const frame=imageFrame(view.clientWidth,view.clientHeight,w,h,mark.rotation,mark.zoom)
    image.style.width=frame.width+'px'
    image.style.height=frame.height+'px'
    stage.style.width=frame.stageWidth+'px'
    stage.style.height=frame.stageHeight+'px'
    view.scrollTo(mark.x,mark.y)
  }
  function zoom(value:number,at=center(),to=at){
    if(!Number.isFinite(value))return
    const old=image.getBoundingClientRect()
    if(!old.width||!old.height)return
    mark.zoom=clampZoom(value)
    layout()
    const next=image.getBoundingClientRect()
    // Keep the same point in the rotated image under the moving midpoint.
    view.scrollBy(next.left+(at.x-old.left)*next.width/old.width-to.x,
                  next.top+(at.y-old.top)*next.height/old.height-to.y)
    mark.x=view.scrollLeft
    mark.y=view.scrollTop
    update(mark.zoom)
  }
  let webkit=0
  let touch:{center:Point,distance:number}|undefined
  const point=(e:Gesture)=>Number.isFinite(e.clientX)&&Number.isFinite(e.clientY)&&(e.clientX||e.clientY)?
    {x:e.clientX,y:e.clientY}:center()
  view.addEventListener('wheel',e=>{
    if(!e.ctrlKey)return
    e.preventDefault()
    if(webkit||touch)return
    const delta=e.deltaY*(e.deltaMode===1?16:e.deltaMode===2?view.clientHeight:1)
    zoom(mark.zoom*Math.exp(-delta*.005),{x:e.clientX,y:e.clientY})
  },options)
  view.addEventListener('gesturestart',e=>{
    e.preventDefault()
    if(!touch)webkit=mark.zoom
  },options)
  view.addEventListener('gesturechange',event=>{
    event.preventDefault()
    const e=event as Gesture
    if(webkit&&!touch&&e.scale>0)zoom(webkit*e.scale,point(e))
  },options)
  // A trackpad gesture may finish over a tab or the adjacent conversation.
  window.addEventListener('gestureend',e=>{
    if(webkit)e.preventDefault()
    webkit=0
  },{...options,capture:true})
  function handleTouch(e:TouchEvent){
    // Fingers can begin on different descendants of the preview.
    const points=Array.from(e.touches).filter(p=>p.target instanceof Node&&view.contains(p.target))
    const [a,b]=points
    if(!a||points.length>2){touch=undefined;return}
    const next=b?{center:{x:(a.clientX+b.clientX)/2,y:(a.clientY+b.clientY)/2},distance:Math.hypot(b.clientX-a.clientX,b.clientY-a.clientY)}
      :{center:{x:a.clientX,y:a.clientY},distance:0}
    if(e.type==='touchmove'&&touch){
      e.preventDefault()
      if(touch.distance&&next.distance)zoom(mark.zoom*next.distance/touch.distance,touch.center,next.center)
      else if(!b){
        view.scrollBy(touch.center.x-next.center.x,touch.center.y-next.center.y)
        mark.x=view.scrollLeft
        mark.y=view.scrollTop
      }
    }
    touch=next
  }
  for(const name of ['touchstart','touchmove','touchend','touchcancel'] as const)view.addEventListener(name,handleTouch,options)
  window.addEventListener('blur',()=>{webkit=0;touch=undefined},options)
  const resize=new ResizeObserver(layout)
  resize.observe(view)
  image.addEventListener('load',layout,options)
  layout()
  return {zoom,close(){ctrl.abort();resize.disconnect()}}
}
