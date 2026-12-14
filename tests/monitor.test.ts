import { test, before, after } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync, mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { createServer } from 'node:http'
import { setTimeout as wait } from 'node:timers/promises'
import { chromium, type Browser } from 'playwright'

let browser:Browser
const source=readFileSync('dist/probe.js','utf8')
before(async()=>{browser=await chromium.launch({headless:true})})
after(async()=>{await browser?.close()})

test('stock indicators on local fixtures, no network', async()=>{
  const page=await browser.newPage()
  const url='https://item.jd.com/10001.html'
  let html=''
  await page.route('**/*',route=>route.fulfill({contentType:'text/html; charset=utf-8',body:html}))
  const verify=async(content:string,expect:string,spec='85%',area='',site='jd',address=url)=>{
    html=content;await page.goto(address)
    const args=[site,address,spec,area,false]
    const value=await page.evaluate('(()=>{'+source+';return inspectProduct(...'+JSON.stringify(args)+')})()')
    assert.equal(value.Status,expect,JSON.stringify([value,content]))
  }
  const buy='<button>加入购物车</button>'
  const title='<h1>酵母蛋白粉 85% 500g</h1>'
  const missing='<button>到货通知</button>'
  await verify(title+buy,'available','85%,500g')
  await verify(title+buy,'unknown','85%,50g')
  await verify(title+'<div data-sku>85%</div><div data-sku class="selected">70%</div>'+buy,'unknown')
  await verify(title+'<div data-sku class="selected">85%</div>'+missing,'soldout')
  await verify(title+'<button disabled>立即购买</button>','unknown')
  await verify(title+'<div id="store-prompt">无货</div>'+buy,'unknown')
  await verify(title+'<button>到货通知</button><aside>'+buy+'</aside>','soldout')
  await verify(title+buy+'<div>请完成安全验证</div>','verify')
  await verify('<div>请先登录</div>','verify')
  await verify(title+buy,'unknown','85%','南山区')
  await verify(title+buy+'<div data-region>深圳市南山区</div>','available','85%','南山区')
  await verify('<h1>含量185%</h1>'+buy,'unknown')
  await verify('','unknown')
  await verify(title+missing,'soldout','85%','','tb','https://item.taobao.com/item.htm?id=12')
  await verify(title+buy,'available','85%','','pdd','https://mobile.yangkeduo.com/goods.html?goods_id=45')
  await verify(title+buy,'available','85%','','dy','https://haohuo.jinritemai.com/views/product/item2?id=67')
  await page.close()
})

test('dashboard, login gate, notification state and mobile layout', {timeout:65000},async()=>{
  const dir=mkdtempSync(join(tmpdir(),'stockwatch-test-'))
  const mock=createServer(async (req,res)=>{
    let data=''
    for await(const chunk of req)data+=chunk
    if(req.url?.startsWith('/vnc.html')){res.setHeader('Content-Type','text/html');res.end('<strong>Local login fixture</strong>');return}
    res.setHeader('Content-Type','application/json')
    if(req.url==='/session'){res.end('{"value":{"sessionId":"testchrome"}}');return}
    if(req.url?.endsWith('/execute/sync')){
      const {args}=JSON.parse(data)
      res.end(JSON.stringify({value:{Status:args[4]?'ready':'soldout',Detail:'目标规格显示缺货'}}));return
    }
    res.end('{"value":null}')
  })
  await new Promise<void>(r=>mock.listen(0,'127.0.0.1',r))
  const bind=mock.address()
  assert(bind&&typeof bind!=='string')
  const driver='http://127.0.0.1:'+bind.port
  const alloc=createServer()
  await new Promise<void>(r=>alloc.listen(0,'127.0.0.1',r))
  const address=alloc.address()
  assert(address&&typeof address!=='string')
  const listen='127.0.0.1:'+address.port
  await new Promise<void>(r=>alloc.close(()=>r()))
  const child=spawn(resolve(process.platform==='win32'?'stockwatch.exe':'stockwatch'),[],{
    env:{...process.env,DB_PATH:join(dir,'check.db'),LISTEN:listen,STOCKWATCH_PASSWORD:'test-only-password',DRIVER_URL:driver,NOVNC_URL:driver,PUSHPLUS_TOKEN:''},windowsHide:true})
  const page=await browser.newPage({viewport:{width:1330,height:840},httpCredentials:{username:'admin',password:'test-only-password'}})
  const issues:string[]=[]
  page.on('pageerror',e=>issues.push(e.message))
  page.setDefaultTimeout(12000)
  try{
    const root='http://'+listen
    for(let i=0;i<60;i++){
      if(await fetch(root+'/healthz').then(r=>r.ok).catch(()=>false))break
      await wait(125)
    }
    await page.goto(root)
    await page.getByText('还没有监控商品').waitFor()
    await wait(750)
    if(process.env.CAPTURE)await page.screenshot({path:join(process.env.CAPTURE,'stockwatch-home.png')})
    await page.locator('#new').click()
    await page.locator('[name=URL]').fill('https://item.jd.com/10001.html?from=fixture')
    await page.locator('[name=Name]').fill('酵母蛋白粉')
    await page.locator('[name=Spec]').fill('85%,500g')
    await page.getByText('保存监控').click()
    await page.locator('.tag.pending').waitFor()
    assert.equal(await page.locator('.product a').getAttribute('href'),'https://item.jd.com/10001.html')
    await page.locator('#accounts [data-site=jd]').click()
    await page.frameLocator('#screen iframe').getByText('Local login fixture').waitFor()
    await page.getByText('我已完成，恢复检查').click()
    await page.locator('.tag.soldout').waitFor({timeout:20000})
    await page.locator('.more').click()
    await page.getByText('校对商品').click()
    await page.locator('#preview').click()
    await page.getByText('缺货 · 目标规格显示缺货',{exact:true}).waitFor()
    await page.getByText('退出窗口').click()
    await page.locator('.more').click()
    await page.getByText('暂停',{exact:true}).click()
    await page.locator('.tag.paused').waitFor()
    await page.setViewportSize({width:390,height:844})
    assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
    if(process.env.CAPTURE)await page.screenshot({path:join(process.env.CAPTURE,'stockwatch-mobile.png'),fullPage:true})
    await page.locator('.more').click()
    await page.getByText('编辑',{exact:true}).click()
    page.once('dialog',d=>d.accept())
    await page.locator('#remove').click()
    await page.getByText('还没有监控商品').waitFor()
    await page.locator('.tabs [data-view=accounts]').click()
    await page.locator('#accounts [data-site=jd]').waitFor()
    await page.locator('#prefs').click()
    await page.getByText('去配置').click()
    await page.locator('#detail a').waitFor()
    await page.keyboard.press('Escape')
    await page.locator('.tabs [data-view=items]').click()
    assert.deepEqual(issues,[])
  }finally{
    await page.close()
    if(child.exitCode===null){const done=once(child,'exit');child.kill();await done}
    mock.closeAllConnections();mock.close()
    rmSync(dir,{recursive:true,force:true})
  }
})

test('filter state, responsive navigation and focus during polling',async()=>{
  const page=await browser.newPage({viewport:{width:1340,height:820},deviceScaleFactor:1.5})
  page.setDefaultTimeout(6000)
  const issues:string[]=[]
  page.on('pageerror',e=>issues.push(e.message))
  const now=Math.floor(Date.now()/1000)
  // Only the test browser sees these records. They never enter the user's database.
  const fixtures=[
    ['jd','原味酵母蛋白粉','85% · 500 g','available',10],
    ['tb','酵母蛋白粉 · 独立装','85% · 20 g × 15 袋','soldout',30],
    ['pdd','酵母蛋白粉 · 经典原味','85% · 1 kg','soldout',10],
    ['dy','酵母蛋白粉 · 便携装','85% · 25 g × 10 袋','available',20],
    ['jd','可可味酵母蛋白粉','85% · 450 g','unknown',10],
    ['tb','酵母蛋白粉 · 双罐装','85% · 500 g × 2','available',60],
    ['pdd','酵母蛋白粉 · 补充装','85% · 500 g','paused',30],
  ] as const
  const Watches=fixtures.map(([Site,Name,Spec,Status,Minutes],i)=>({
    Site,Name:String(Name),Spec,Status,Minutes,Paused:Status==='paused',ID:i+1,URL:'https://example.invalid/'+i,
    Area:'',Checked:now-120-i*230,LastKnown:'',Detail:''
  }))
  const Accounts=Object.fromEntries(['jd','tb','dy','pdd'].map(k=>[k,{Status:'ready'}]))
  const Events=[{ID:22,Text:'原味酵母蛋白粉 · 85% 已补货',Site:'jd',At:now,Delivery:'站内',Link:'https://example.invalid/1'}]
  const snap=async(name:string)=>{
    if(process.env.CAPTURE)await page.screenshot({path:join(process.env.CAPTURE,'stockwatch-'+name+'.png')})
  }
  const files:Record<string,[string,string]>={
    '/':['text/html','web/index.html'], '/style.css':['text/css','web/style.css'], '/app.js':['text/javascript','dist/app.js']
  }
  let polls=0
  await page.route('**/*',route=>{
    const path=new URL(route.request().url()).pathname
    if(path==='/api'){
      polls++
      return route.fulfill({json:{Accounts,Watches,Events,Manual:null,Push:false,Busy:false}})
    }
    if(!files[path])return route.abort()
    const [contentType,file]=files[path]
    return route.fulfill({contentType:contentType+'; charset=utf-8',body:readFileSync(file)})
  })
  try{
    await page.goto('http://localhost/')
    await page.locator('.product').first().waitFor()
    await snap('desktop')
    await page.locator('#new').click()
    await page.locator('[name=Name]').fill('酵母蛋白粉')
    await page.locator('[name=Spec]').fill('85%, 500g')
    await wait(260)
    await snap('form')
    await page.keyboard.press('Escape')
    await page.locator('#filters [data-site=soldout]').click()
    assert.equal(await page.locator('.product').count(),2)
    await page.keyboard.press('Control+k')
    await page.keyboard.type('1 kg')
    assert.equal(await page.locator('.product').count(),1)
    await page.locator('#logTab').click()
    await page.locator('.event').waitFor()
    await page.locator('#filters [data-site=soldout]').click()
    assert.equal(await page.locator('#query').inputValue(),'1 kg')
    await page.locator('.more').first().focus()
    const initial=polls
    await page.waitForResponse(r=>r.url().endsWith('/api'))
    await wait(80)
    assert(polls>initial && await page.locator('.more').evaluate(el=>el===document.activeElement))
    await page.locator('#query').fill('')
    await page.locator('#filters [data-site=all]').click()
    await page.locator('#toggle').click()
    assert(!await page.locator('#sidebar').isVisible())
    await page.locator('#toggle').click()
    await page.emulateMedia({colorScheme:'dark'})
    await wait(200)
    await snap('dark')
    await page.emulateMedia({colorScheme:'light',reducedMotion:'reduce'})
    for(const width of [1191,1024,913,835,761,760,430,390,320]){
      await page.setViewportSize({width,height:844})
      assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),'overflow at '+width)
      if(width===390)await snap('phone')
    }
    await page.locator('#compactFilters [data-site=paused]').click()
    await page.locator('.tabs [data-view=events]').click()
    await page.locator('.tabs [data-view=items]').click()
    assert.equal(await page.locator('.tag.paused').count(),1)
    Accounts.pdd.Status='verify'
    const longName='酵母蛋白粉原味独立包装组合装'.repeat(4)
    Watches[0]={...Watches[0],Name:longName}
    await page.reload()
    await page.locator('.tag.verify').waitFor()
    await page.getByRole('button',{name:'管理 '+longName}).click()
    await page.locator('#options').waitFor()
    assert(await page.evaluate(()=>{
      const dialog=document.querySelector('dialog[open]')!
      return document.documentElement.scrollWidth<=innerWidth && dialog.scrollWidth<=dialog.clientWidth
    }))
    await page.keyboard.press('Escape')
    await page.locator('.tabs [data-view=accounts]').click()
    await page.locator('#accountAttention').waitFor()
    await page.getByRole('button',{name:'拼多多，去验证'}).waitFor()
    assert.deepEqual(issues,[])
  }finally{await page.close()}
})
