// Package remote is the other computers that convert for this server: pairing one to the server,
// the token it is given, the presence a heartbeat keeps, and the client the worker runs.
//
// Pairing (L-REM-1): the page makes a code that lives ten minutes and works once; the other machine
// posts the code and its name and waits; the person Allows it and the server mints that worker its
// own token, kept here only as a hash. The token works on /api/worker/v2/* and nowhere else. A
// refused code waits 500 ms, and ten refusals from one address in fifteen minutes block it. Only a
// plain-HTTP call from the LAN or the same machine is accepted, and never through a proxy.
package remote
