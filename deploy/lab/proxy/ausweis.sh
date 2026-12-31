#!/bin/bash
# Zertifikate des Labor-Proxys, läuft im Behälter „proxy-cert“. Alles entsteht hier und bleibt im Behälter, nichts davon gehört ins Repository.
#   ausweis.sh start                        Stammzertifikate und Zertifikat des Proxys, falls noch keine da sind
#   ausweis.sh neu <name> [ca] [tage] [zweck]   Zertifikat samt Schlüssel (PEM) ausgeben; ca: kunden (Vorgabe) oder fremd
set -eu
P=/pki; mkdir -p $P; cd $P
ca() { openssl req -x509 -newkey rsa:2048 -nodes -keyout "$1-ca.key" -out "$1-ca.pem" -subj "/CN=$2" -days 30 -addext keyUsage=critical,keyCertSign,cRLSign 2>/dev/null; }
sign() { # sign <datei> <name> <ca> <tage> <zweck> [san]
  openssl req -newkey rsa:2048 -nodes -keyout "$1.key" -out "$1.csr" -subj "/CN=$2" 2>/dev/null
  openssl x509 -req -in "$1.csr" -CA "$3-ca.pem" -CAkey "$3-ca.key" -set_serial "0x$(openssl rand -hex 8)" -days "$4" -out "$1.pem" \
    -extfile <(printf 'basicConstraints=critical,CA:false\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=%s\n%s\n' "$5" "${6:+subjectAltName=$6}") 2>/dev/null
}
case ${1:-} in
  start)
    [[ -s proxy.pem ]] || { ca proxy "Labor Proxy CA"; ca kunden "Labor Kunden CA"; ca fremd "Fremde CA"; sign proxy proxy.labor.example proxy 30 serverAuth IP:172.31.77.6; }
    chmod 644 ./*.pem; chown proxy proxy.key ;;
  neu) sign "neu.$$" "$2" "${3:-kunden}" "${4:-20}" "${5:-clientAuth}"; cat "neu.$$.pem" "neu.$$.key"; rm -f "neu.$$".* ;;
  *) echo "start oder neu" >&2; exit 2 ;;
esac
