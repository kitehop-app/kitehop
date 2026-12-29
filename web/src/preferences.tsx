import {useState} from 'react'
import {setPreference, type Preferences, type Status} from './api'
import {Icon} from './art'
import {Relay} from './relay'
import {describe, useT} from './language'
import {useLifetime} from './live'
import pdfLicense from 'pdfjs-dist/LICENSE?raw'
import markedLicense from '../node_modules/marked/LICENSE?raw'
import mathLicense from '../node_modules/katex/LICENSE?raw'

type Field = keyof Preferences
interface Option<K extends Field> {
  value: Preferences[K]
  label: string
  example?: string
}

function useChoices(systemZh: boolean) {
  const t = useT()
  const system = t('Follow system','跟随系统')
  const current = systemZh ? '简体中文' : 'English'
  return {
    language: {
      title: t('Language / 语言','语言 / Language'),
      options: [
        {value:'system', label:system, example:current},
        {value:'zh', label:'简体中文'},
        {value:'en', label:'English'},
      ],
    },
    preview: {
      title: t('Notification preview','通知预览'),
      options: [
        {value:'private', label:t('Private','隐私'), example:t('New message','有新消息')},
        {value:'source', label:t('Source only','仅来源'), example:t('New message from MacBook Pro','来自 MacBook Pro 的新消息')},
        {value:'full', label:t('Full preview','完整预览'), example:t('MacBook Pro: Bring your camera tomorrow.','MacBook Pro：明天记得带相机。')},
      ],
    },
  } satisfies {[K in Field]: {title:string, options:Option<K>[]}}
}

export function Settings({open,status,systemZh,back}: {open:boolean,status?:Status,systemZh:boolean,back:()=>void}) {
  const t=useT()
  const choices=useChoices(systemZh)
  const prefs=status?.preferences
  const life=useLifetime()
  const [error,setError]=useState<unknown>()
  const [busy,setBusy]=useState(false)
  async function choose(field:Field,value:Preferences[Field]){
    const signal=life.current
    if(!signal||signal.aborted||busy)return
    setBusy(true);setError(null)
    // A preference is local to this installation and survives navigation.
    try{await setPreference(field,value,AbortSignal.timeout(8000))}
    catch(err){if (!signal.aborted)setError(err)}
    finally{if(!signal.aborted)setBusy(false)}
  }
  if(!open||!status)return null
  return <section className="settings-page">
    <header className="top"><button className="icon" onClick={back} title={t('Back','返回')}><Icon name="previous"/></button>
      <h1>{t('Settings','设置')}</h1></header>
    <div className="settings-scroll"><div className="settings-inner">
      {!prefs ? <p>{t('Update and restart KiteHop to change these settings.','请更新并重启 KiteHop 以修改设置。')}</p> :
        (['language','preview'] as const).map(field=><section key={field}>
          <h2><Icon name={field==='language'?'globe':'bell'} size={18}/>{choices[field].title}</h2>
          <div className="option-list" aria-busy={busy}>
            {choices[field].options.map(({value,label,example})=>{
              const current=value===prefs[field]
              const hint=example?'setting-'+field+'-'+value:undefined
              return <button key={value} data-value={value} aria-disabled={busy} aria-pressed={current}
                aria-label={label} aria-describedby={hint} onClick={()=>void choose(field,value)}>
                <span>{label}{example&&<small id={hint}>{example}</small>}</span>
                <i>{current&&<Icon name="check" size={14}/>}</i>
              </button>
            })}
          </div>
          <p>{field==='language'?t('Only on this computer.','仅影响这台电脑。'):
            t('Turn notifications on in the tray. Full previews can appear on your lock screen.','从托盘菜单开启通知。完整预览可能在锁屏时显示消息正文。')}</p>
        </section>)}
      {!!error&&<p role="alert">{describe(error,t)}</p>}
      <section>
        <h2><Icon name="relay" size={18}/>{t('Clipboard relay','剪贴板接力')}</h2>
        <Relay/>
      </section>
      <details className="licenses"><summary>PDF.js · Apache License 2.0</summary><pre>{pdfLicense}</pre></details>
      <details className="licenses"><summary>Marked · MIT</summary><pre>{markedLicense}</pre></details>
      <details className="licenses"><summary>KaTeX · MIT</summary><pre>{mathLicense}</pre></details>
    </div></div>
  </section>
}
