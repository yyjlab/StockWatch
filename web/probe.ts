// Compiled separately and evaluated only on a product page. Never read form values or cookies.
function inspectProduct(site: string, raw: string, spec: string, area: string, manual: boolean) {
  const result = (Status: string, Detail: string) => ({ Status, Detail })
  const unknown = (why: string) => result('unknown', why)
  const onScreen = (node: Element) => {
    const style = getComputedStyle(node)
    return node.getClientRects().length > 0 && style.visibility !== 'hidden' && style.display !== 'none' && style.opacity !== '0'
  }
  const elements = (css: string) => Array.from(document.querySelectorAll<HTMLElement>(css)).filter(onScreen)
  const compact = (s: string) => s.normalize('NFKC').toLowerCase().replace(/\s+/g, '')
  const text = (el: HTMLElement) => compact(el.innerText || el.getAttribute('aria-label') || '')
  const body = document.body?.innerText || ''
  const challenge = /完成验证|请.{0,6}安全验证|拖动.{0,8}滑块|访问(过于频繁|太频繁|受限)|请先登录|登录后(继续|才能|查看商品)|请登录后|操作过于频繁|请进行验证|验证后继续|账号存在风险|人机验证|请完成拼图|请重新登录|登录已过期|请求频繁|too many requests|access denied/i
  const blockers = 'iframe[src*="captcha"], [id*="captcha" i], [class*="captcha" i], [role="dialog"] input[type=password]'
  if (challenge.test(body.slice(0,3500)) || elements(blockers).length ||
      /(^|\.)(passport|login|verify|captcha|safe)\./i.test(location.hostname) ||
      /\/(login|captcha|verify)(?:[./_]|$)/i.test(location.pathname) ||
      /扫码登录|账号登录|短信登录|密码登录|安全验证/.test(document.title) ||
      (/扫码登录|手机号登录|短信登录|密码登录/.test(body) && body.length < 1700)) {
    return result('verify', '需要在平台页面完成登录或安全验证')
  }
  const domains: Record<string, string[]> = {
    jd:['jd.com'], tb:['taobao.com','tmall.com'], pdd:['yangkeduo.com','pinduoduo.com'], dy:['douyin.com','jinritemai.com']
  }
  if (location.protocol !== 'https:' || !domains[site]?.some(d => location.hostname === d || location.hostname.endsWith('.'+d))) {
    return unknown('页面已跳转，请确认商品地址')
  }
  if (!body.trim() || document.readyState === 'loading') return unknown('页面尚未加载')
  if (manual) return result('ready', '用户确认')
  if (/(商品已下架|该商品不存在|访问异常|网络开小差|商品不存在|打开.*APP.*查看|商品已失效|页面不存在|无法访问此网站)/i.test(body.slice(0,800))) {
    return unknown('商品页不可用或需要在客户端打开')
  }
  const expected = new URL(raw)
  const identity = (u:URL) => u.searchParams.get('goods_id') || u.searchParams.get('id') ||
    u.pathname.match(/\/(\d+)(?:\.html)?\/?$/)?.[1]
  const current = new URL(location.href)
  if (!identity(expected) || identity(current) !== identity(expected)) return unknown('当前商品与监控链接不符')
  for (const k of ['skuId','sku_id','skuID']) {
    if (expected.searchParams.has(k) && expected.searchParams.get(k) !== current.searchParams.get(k)) return unknown('链接中的规格编号已变化')
  }
  if (area && !elements('#area-selected, #store-selector, [class*="address" i], [class*="region" i], [class*="delivery" i], [data-region]').some(n=>text(n).includes(compact(area)))) {
    return unknown('未确认配送地区')
  }
  const headings = elements('h1, [data-product-title], .sku-name, [class*="productTitle" i], [class*="mainTitle" i], [class*="goods-title" i], [class*="goodsName" i], [class*="itemTitle" i]')
  const selected = elements('[aria-checked="true"],[aria-selected="true"],[data-selected="true"],[data-sku].selected,.choose-attrs .selected,#choose-attrs .selected,[class*="sku" i] [class*="selected" i],[class*="sku" i] [class~="active"],[class*="selectedSku" i],[class*="sku" i] [class*="checked" i]')
    .filter(n=>!n.matches('[aria-checked="false"],[aria-selected="false"]') && !/unselected|unchecked|notselected/i.test(n.className))
  const variant = elements('[data-sku], [data-sku-id], [role="radio"], [class*="skuItem" i], [class*="sku-item" i], #choose-attrs .item')
  const single = variant.length === 0 && selected.length === 0
  const labels = single ? [...headings.map(text),compact(document.title)] : selected.map(text)
  const wanted = spec.split(/[,，、]/).map(compact).filter(Boolean)
  // Bound numeric tokens. '85%' must not match '185%' or '0.85%'.
  function includesTerm(label:string, term:string) {
    let i=label.indexOf(term)
    while(i>=0){
      const before=label[i-1] || '', after=label[i+term.length] || ''
      if(!(/^\d/.test(term) && /[.\d]/.test(before)) && !(/\d$/.test(term) && /[.\d]/.test(after))) return true
      i=label.indexOf(term,i+1)
    }
    return false
  }
  if (!wanted.length || !wanted.every(t=>labels.some(l=>includesTerm(l,t)))) return unknown('未匹配已选规格，请校对链接和规格文字')
  const stock = elements('#store-prompt, #stock, [data-stock-status], [class*="stockStatus" i], [class*="stock-state" i], [class*="stockInfo" i], [class*="inventory" i], [class*="saleStatus" i], [class*="soldOut" i]')
  const buy = elements('button, [role="button"], #InitCartUrl, #btn-easybuy, [class*="buyBtn" i], [class*="buy-button" i], [class*="addCart" i], [class*="bottomBar" i] a')
    .filter(n=>!n.closest('aside,[class*="recommend" i],[class*="related" i],[class*="guess" i]'))
  const sold = /无货|缺货|已?售罄|已售完|暂时无货|到货通知|补货提醒|库存不足|无库存|抢光了|已抢光/
  const negative = stock.some(n=>sold.test(text(n))) || buy.some(n=>text(n).length<13 && sold.test(text(n)))
  const available = buy.some(n=>/^(立即购买|加入购物车|加入购物袋|立即抢购|单独购买|发起拼单|立即拼单|马上抢)$/.test(text(n)) &&
    !n.matches(':disabled, [disabled], [aria-disabled="true"], [class*="disabled" i]') && getComputedStyle(n).pointerEvents !== 'none')
  const positive = stock.some(n=>/^(现货|有货|库存充足|现在有货)([，,。！!]|$)/.test(text(n)))
  if (negative && (positive || available)) return unknown('购买按钮和库存提示不一致')
  if (negative) return result('soldout','目标规格显示缺货')
  if (stock.some(n=>/预售|预约|暂不配送|无法配送|不支持配送|不可售/.test(text(n)))) return unknown('暂时无法确认可购买')
  if (available || positive) return result('available',available?'目标规格可购买':'库存栏显示有货')
  return unknown('未读到明确的库存提示')
}
