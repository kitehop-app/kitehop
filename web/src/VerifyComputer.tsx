import {useEffect,useState,type ReactNode} from 'react'
import {client,type Status} from './api'
import {Pair} from './dialog'
import {Logo} from './art'
import {useT,describe} from './language'
import {useLifetime} from './live'

export function VerificationBoundary({children}:{children:ReactNode}){
  const t=useT()
  const [gate,verify]=useState<Status>()
  const [waiting,wait]=useState(true)
  const [failed,fail]=useState(false)
  useEffect(()=>{
    const ctrl=new AbortController()
    const signal=ctrl.signal
    void client('').get<Status>('status',signal).then(status=>{
      if(!signal.aborted&&status.verifying)verify(status)
    },()=>{
      if(!signal.aborted)fail(true)
    }).finally(()=>{if(!signal.aborted)wait(false)})
    return ()=>ctrl.abort()
  },[])
  useEffect(()=>{
    if(gate||failed||waiting)return
    // A late response from a previous service must not discard a live draft.
    // Only a current status may replace the app with the verification page.
    let pending:AbortController|undefined
    function check(event:Event){
      if(pending&&event.type==='focus')return
      pending?.abort()
      pending=new AbortController()
      const signal=pending.signal
      void client('').get<Status>('status',signal).then(status=>{
        if(!signal.aborted&&status.verifying)verify(status)
      },()=>{
        if(!signal.aborted&&event.type==='kitehop-verify')fail(true)
      }).finally(()=>{if(!signal.aborted)pending=undefined})
    }
    window.addEventListener('kitehop-verify',check)
    window.addEventListener('focus',check)
    return ()=>{
      pending?.abort()
      window.removeEventListener('kitehop-verify',check)
      window.removeEventListener('focus',check)
    }
  },[gate,failed,waiting])
  if(gate)return <VerifyComputer initial={gate}/>
  if(waiting||failed)return <section className="verify-device"><Logo/>{failed?
    <><p role="alert">{t('Could not check this computer. Reopen KiteHop to check again.','暂时无法检查设备状态，请重新打开 KiteHop。')}</p>
    <button className="button primary" onClick={()=>location.reload()}>{t('Check again','重新检查')}</button></>:t('Checking this computer…','正在检查这台电脑…')}</section>
  return <>{children}</>
}

function VerifyComputer({initial}:{initial:Status}){
  const t=useT()
  const [active,show]=useState(true)
  const [status,update]=useState(initial)
  const [done,finish]=useState(false)
  const [error,report]=useState<unknown>()
  const life=useLifetime()
  const [busy,wait]=useState(false)
  async function refresh(){
    const signal=life.current
    if(!signal||busy)return
    wait(true)
    report(undefined)
    try {
      const next=await client('').get<Status>('status',signal)
      if(signal.aborted)return
      if(!next.verifying){location.reload();return}
      update(next)
      if(done){
        finish(false)
        report(Error("verification_pending"))
      }else show(true)
    } catch(err){if(!signal.aborted)report(err)}
    finally{if(!signal.aborted)wait(false)}
  }
  if(status.noVerifier)return <section className="verify-device">
    <Logo/><h1>{t('No paired device available','没有可用于验证的设备')}</h1>
    <p>{t('This copy has no other paired device to verify the move. Your original data is still on disk. Open KiteHop on the original computer, pair another device, then transfer again.',
    '迁移的资料里没有其他已配对设备，原数据仍保存在磁盘上。请在原电脑上打开 KiteHop，先配对另一台设备，再重新迁移。')}</p>
  </section>
  return <section className="verify-device">
    <Logo/>
    <h1>{done?t('Computer verified','验证成功'):t('Verify this computer','需要重新验证')}</h1>
    <p>{done?t('On the approving device, choose whether to replace your previous computer or keep both.','请在刚才的设备上选择替换旧电脑或保留两台电脑。'):
      t('After an upgrade or a move, verify this computer once with another paired device. Sync and clipboard sharing are paused.',
      '升级或换机后，需使用另一台已配对设备验证一次。同步和剪贴板接力已暂停。')}</p>
    {!!error&&<p role="alert">{describe(error,t)}</p>}
    <button className="button primary" disabled={busy} onClick={()=>void refresh()}>{done?t('Open KiteHop','打开 KiteHop'):t('Verify with another device','用已配对设备验证')}</button>
    {active&&<Pair active mode="join" status={status} close={()=>show(false)} complete={()=>{show(false);finish(true)}}/>}
  </section>
}
