#!/usr/bin/env bash
# Publishes a made-up auto-op slot to a local broker, for a look at hf_tv
# in the tvOS Simulator without 75auto and without the station broker.
#   mosquitto -p 18830 &        # an anonymous local broker
#   tool/fake_auto_op.sh 127.0.0.1 18830
# Then set the hf_tv login to host 127.0.0.1, port 18830, an empty user.
set -euo pipefail
host=${1:-127.0.0.1}
port=${2:-18830}
p=muehle/hf/auto-op
# Optional callbook picture URL for the DX card, for example a local file
# served with `python3 -m http.server`.
image=${DX_IMAGE:-}
# MANY_DECODES=1 adds 40 decodes per period, as on a busy band.
many=${MANY_DECODES:-}
pub() { mosquitto_pub -h "$host" -p "$port" -q 1 "$@"; }

pub -r -t $p/status -m online
pub -r -t $p/meta -m '{"schema":"1.0","role":"auto-op","link":"none","location":"shack","host":"bwpc","capabilities":{"schema_name":"auto-op/v1","bands":["80m","40m","30m","20m","17m","15m","12m","10m"],"commands":"operate","signed":true}}'

seq=0
while true; do
  now=$(( $(date +%s) * 1000 ))
  period=$(( now / 15000 * 15000 ))
  prev=$(( period - 15000 ))
  off=$(( now - period ))
  seq=$(( seq + 1 ))
  # Cycle the QSO stage chips through every state, one step per update.
  stages=(NEXT CALL RPT R+RPT RPT R+RPT RR73 LOG); froms=("" me dx me dx me dx "")
  stage=${stages[$(( seq % 8 ))]}; from=${froms[$(( seq % 8 ))]}
  extra=""
  if [ -n "$many" ]; then
    for i in $(seq 1 40); do
      extra="$extra,{\"period_start_ms\":$period,\"df\":$(( 200 + i * 55 )),\"snr\":-$(( i % 24 )),\"text\":\"CQ DL$i ABC JO3$(( i % 10 ))\",\"call\":\"DL$i\",\"cq\":true,\"latest\":true}"
    done
  fi
  pub -t $p/state -r -m "$(cat <<JSON
{"ts":"$(date -u +%Y-%m-%dT%H:%M:%SZ)","seq":$seq,"now_ms":$now,
 "session":{"state":"running","rule_set":"everyday.gess","level":"normal","mode":"auto","source":"live"},
 "start":{"rule_sets":["everyday.gess"],"last":{"rule_set":"everyday.gess","mode":"auto"}},
 "station":{"band":"20m","dial_hz":14074000,"mode":"FT8","dx_call":"VK9XQ","dx_entity":"Christmas Island",
  "path":{"de_lat":52.188,"de_lon":7.875,"dx_lat":-10.45,"dx_lon":105.69},
  "dx_name":"Test Operator","dx_image":"$image","dx_km":12345,
  "tx_df":1487,"rx_df":1502,"tx_enabled":true,"transmitting":$([ $(( (period / 15000) % 2 )) -eq 0 ] && echo true || echo false),
  "period_ms":15000,"slot_offset_ms":$off,"band_change":null,"decode_count":9,"last_decode_end_ms":$prev,
  "qso_stage":"$stage","qso_stage_from":"$from","try_count":0,"repeat_count":1,"target_choice":"follow"},
 "presence_end_ms":$(( now + 1500000 )),"pending":null,
 "current":{"id":41,"time_ms":$prev,"rule":"call-needed","action":"call-station","call":"VK9XQ","band":"20m","result":"took-effect","cause":"","gate_reason":"","reason":"dxcc VK9"},
 "idle":null,"hint":"","arm":{"source":"","until_ms":0},"latched":false,"stop_unconfirmed":false,"stop_reason":"","cycle_error":"",
 "decodes":[
  {"period_start_ms":$period,"df":1502,"snr":-14,"text":"DL2XYZ VK9XQ RR73","call":"VK9XQ","needed":true,"to_me":true,"latest":true},
  {"period_start_ms":$period,"df":1210,"snr":-3,"text":"CQ K1ABC FN42","call":"K1ABC","cq":true,"latest":true},
  {"period_start_ms":$period,"df":640,"snr":-19,"text":"JA1XYZ W5ABC EM10","call":"W5ABC","latest":true},
  {"period_start_ms":$period,"df":1530,"snr":-8,"text":"VK9XQ G4ABC -12","call":"G4ABC","latest":true},
  {"period_start_ms":$period,"df":2210,"snr":2,"text":"CQ DX ZS6ABC KG33","call":"ZS6ABC","cq":true,"needed":true,"latest":true},
  {"period_start_ms":$prev,"df":1502,"snr":-15,"text":"DL2XYZ VK9XQ R-11","call":"VK9XQ","needed":true,"to_me":true},
  {"period_start_ms":$prev,"df":980,"snr":-11,"text":"OH2ABC EA3XYZ 73","call":"EA3XYZ"},
  {"period_start_ms":$prev,"df":1890,"snr":-21,"text":"CQ PY2ABC GG66","call":"PY2ABC","cq":true}$extra],
 "tx_lines":[{"period_start_ms":$(( prev - 15000 )),"band":"20m","df":1487,"text":"VK9XQ DL2XYZ R-09"}],
 "bands":[{"band":"80m","seen":false,"value":4,"beam":"NE"},{"band":"40m","seen":true,"count":12,"value":11,"beam":"WSW"},{"band":"30m","seen":true,"value":9},
  {"band":"20m","seen":true,"count":9,"value":10,"beam":"SSE"},{"band":"17m","seen":true,"value":14,"beam":"W"},{"band":"15m","seen":false},
  {"band":"12m","seen":false,"value":null},{"band":"10m","seen":true,"value":7}],
 "log":[{"id":41,"time_ms":$prev,"action":"call-station","call":"VK9XQ","band":"20m","result":"took-effect"},
  {"id":40,"time_ms":$(( now - 300000 )),"action":"call-station","call":"JA1AAA","band":"20m","result":"refused","gate_reason":"The antenna is grounded."},
  {"id":39,"time_ms":$(( now - 600000 )),"action":"send-cq","band":"20m","result":"took-effect"}],
 "health":[{"interface":"digimode","name":"WSJT-X","fresh":true,"reason":""}],
 "rig":{"present":true,"ok":true,"name":"rigctld","reason":""},"clock_failing":false,
 "remote":{"commands":"operate","last_cmd":null},"error":""}
JSON
)"
  for _ in 1 2 3 4 5 6 7; do
    sleep 2
    now=$(( $(date +%s) * 1000 ))
    pub -t $p/beat -m "{\"ts\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\",\"state_seq\":$seq,\"now_ms\":$now,\"slot_offset_ms\":$(( now % 15000 ))}"
  done
done
