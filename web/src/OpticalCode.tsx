import {useEffect,useLayoutEffect,useRef,useState} from 'react'
import {opticalCode,scannedDigits} from './pairCode'
import {useT} from './language'

export function OpticalCode({code}:{code:string}) {
  const ref=useRef<HTMLCanvasElement>(null)
  const [shown,ready]=useState('')
  useEffect(()=>{
    let active=true
    const canvas=ref.current
    if(canvas)void import('qrcode').then(async qr=>{
      if(!active)return
      await qr.toCanvas(canvas,opticalCode(code),{margin:4,scale:6})
      if(active)ready(code)
    }).catch(()=>{})
    return ()=>{active=false}
  },[code])
  return <canvas className="pair-qr" ref={ref} hidden={!code||shown!==code} aria-hidden="true"/>
}

export function OpticalReader({submit}:{submit:(code:string)=>void}) {
  const t=useT()
  const [open,toggle]=useState(false)
  const [issue,report]=useState<'invalid'|'camera'>()
  const video=useRef<HTMLVideoElement>(null)
  const send=useRef(submit)
  useLayoutEffect(()=>{send.current=submit})
  useLayoutEffect(()=>{
    const preview=video.current
    if(!open||!preview)return
    let alive=true,stream:MediaStream|undefined,timer=0
    function stop(){
      alive=false
      clearTimeout(timer)
      stream?.getTracks().forEach(track=>track.stop())
      if(preview)preview.srcObject=null
    }
    function close(){stop();toggle(false)}
    function visibility(){if(document.hidden){report(undefined);close()}}
    async function start(){
      const camera=await navigator.mediaDevices.getUserMedia({video:{facingMode:{ideal:'environment'}},audio:false})
      stream=camera
      if(!alive){stop();return}
      preview!.srcObject=camera
      await preview!.play()
      const {default:scan}=await import('jsqr')
      const canvas=document.createElement('canvas')
      const ctx=canvas.getContext('2d',{willReadFrequently:true})
      if(!ctx)throw Error('camera')
      function frame(){
        if(!alive)return
        try{readFrame()}catch{close();report('camera')}
      }
      function readFrame(){
        const w=preview!.videoWidth,h=preview!.videoHeight
        const k=Math.min(1,720/Math.max(w,h))
        if(w&&h&&preview!.readyState>=2){
          canvas.width=Math.round(w*k);canvas.height=Math.round(h*k)
          ctx!.drawImage(preview!,0,0,canvas.width,canvas.height)
          const data=ctx!.getImageData(0,0,canvas.width,canvas.height)
          const qr=scan(data.data,data.width,data.height)
          if(qr){
            const digits=scannedDigits(qr.data)
            if(digits){report(undefined);close();send.current(digits);return}
            report('invalid')
          }
        }
        timer=window.setTimeout(frame,160)
      }
      frame()
    }
    void start().catch(()=>{if(alive){close();report('camera')}})
    document.addEventListener('visibilitychange',visibility)
    window.addEventListener('pagehide',close)
    return ()=>{stop();document.removeEventListener('visibilitychange',visibility);window.removeEventListener('pagehide',close)}
  },[open])
  return <div className="scan-pair">
    {open&&<video ref={video} muted playsInline/>}
    <button type="button" className="button" onClick={()=>{report(undefined);toggle(!open)}}>
      {open?t('Stop scanning','停止扫描'):t('Scan pairing code','扫描配对码')}
    </button>
    {issue&&<p role="status">{issue==='invalid'?t('Scan the code shown in KiteHop.','请扫描 KiteHop 显示的二维码。'):
      t('Camera unavailable. Enter the six digits below.','相机不可用，请在下方输入六位数字。')}</p>}
  </div>
}
