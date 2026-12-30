import { attachNotificationPeer, detachNotificationPeer } from '../../utils/live'

// A signed in tab's private notification socket. The browser's session cookie
// is forwarded to the API, which decides who it belongs to; only notice ids
// travel and each account hears only its own signals.
export default defineWebSocketHandler({
  open(peer) {
    const cookie = peer.request?.headers?.get('cookie') ?? ''
    if (!attachNotificationPeer(peer, cookie)) peer.close(1008, 'sign in required')
  },
  close(peer) {
    detachNotificationPeer(peer, peer.request?.headers?.get('cookie') ?? '')
  },
  error(peer) {
    detachNotificationPeer(peer, peer.request?.headers?.get('cookie') ?? '')
  },
})
