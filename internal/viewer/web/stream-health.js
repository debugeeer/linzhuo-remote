export function streamHealth({received,lost,rtt,decode,stalled,sender,dropped,elapsed}) {
  const recent = Number.isFinite(elapsed) && elapsed > 0 && elapsed < 6;
  const counters = Number.isSafeInteger(received) && received >= 0 && Number.isSafeInteger(lost) && lost >= 0;
  const total = counters ? received + lost : 0;
  const loss = recent && total > 0 ? lost * 100 / total : null;
  const target = Number.isFinite(sender?.targetFPS) && sender.targetFPS > 0 ? sender.targetFPS : null;
  let warning = "";
  if ((loss !== null && total >= 30 && loss >= 2) || (Number.isFinite(rtt) && rtt >= 100)) {
    warning = "网络延迟或丢包偏高，建议降低码率";
  } else if (recent && received > 0 && (stalled || (dropped && Number.isFinite(decode) && decode > 1000 / (target || 60)))) {
    warning = "收包后解码跟不上，建议降低分辨率";
  } else if (target && Number.isFinite(sender.gaps) && sender.gaps >= 2 &&
      Number.isFinite(sender.txFPS) && sender.txFPS >= 0 && sender.txFPS < target * .7) {
    warning = "被控端出帧不稳，请检查采集与编码负载";
  }
  return { loss, warning };
}
