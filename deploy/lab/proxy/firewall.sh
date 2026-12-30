#!/bin/bash
# LAB_FREI: Ziele, die nicht aufgebrochen werden (regulärer Ausdruck).
iptables -t nat -A POSTROUTING -o eth0 -j MASQUERADE
iptables -t nat -A PREROUTING -i eth0 -p tcp --dport 443 -j REDIRECT --to-port 8080
exec mitmdump --mode transparent --set confdir=/ca --set connection_strategy=lazy -q ${LAB_FREI:+--ignore-hosts "$LAB_FREI"}
