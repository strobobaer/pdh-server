//go:build schonerlabor

package main

// laborBuild ist nur im Laborbau (-tags schonerlabor) true: schaltet http, "--fenster" und
// "--dauer" frei. Der Serverbau verwendet dieses Tag nie.
const laborBuild = true
