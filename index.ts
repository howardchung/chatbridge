import * as sdk from "matrix-js-sdk";
import { RoomEvent } from "matrix-js-sdk";
import http from 'node:http';

const myUserId = "@smokestackcat:synapse.jrgrover.com";
const myAccessToken = "***REMOVED***";
const matrixClient = sdk.createClient({
    baseUrl: "https://synapse.jrgrover.com",
    accessToken: myAccessToken,
    userId: myUserId,
});

const roomIds = {
    "Terraforming Mars? I hardly know hars":"!WMSmCfPqsLoLdkwdRZ:synapse.jrgrover.com",
    "Discord":"!RTHYPqwQvnacsvGXyV:synapse.jrgrover.com",
    "Signal bridge bot":"!xXIyqkWYUgwBaXKssz:synapse.jrgrover.com",
    "Meta messenger bridge bot":"!ByIgyZxTnjpGjuIkaI:synapse.jrgrover.com",
    "Text Channels":"!PYnOJhnCMrWGsLfobW:synapse.jrgrover.com",
    "Cock & Ball Smashers 🏸🥒":"!OcRSWybMwMftGoBPCz:synapse.jrgrover.com",
    "test chat messenger":"!XQxntVMpeQjWMrJsWA:synapse.jrgrover.com",
    "Signal (+12066598742)":"!vBCknRGMtwTxThxKbS:synapse.jrgrover.com",
    "Facebook Messenger (Smokestack Cat)":"!zOPOGFkSTMEnETIOCX:synapse.jrgrover.com",
    "test chat signal":"!jCTDogYAFniNVlVfss:synapse.jrgrover.com",
    "Discord bridge bot":"!CCUpKgkLojPlljqlXq:synapse.jrgrover.com",
    "#game-night-chat":"!ztLlIJJaQZYgrXwODw:synapse.jrgrover.com",
    "Cock & Ball Smashers":"!gsUijJkveRdeBWYqEj:synapse.jrgrover.com",
    "Voice Channels":"!zmZIOfUnkEPMlzdhfp:synapse.jrgrover.com",
    "al dente Board Games Committee":"!CWodsADoorzQLUjJro:synapse.jrgrover.com",
    "Thomas the Twisted Tea Engine":"!KkCzfyzTazkXiCYpUK:synapse.jrgrover.com",
    "#mars-online":"!GyRqqMMBVRXvUefhXe:synapse.jrgrover.com",
    "ml":"!GTGNWoizAUjtJMTwOJ:synapse.jrgrover.com",
    "al dente games": "!XgaAMFmvcQWbtVUWIA:synapse.jrgrover.com",
    "Trivia Team": "!hHHTyTnyStnpZCApny:synapse.jrgrover.com",
    "crunchy games": "!ANbWczTjVKmmnvVkUi:synapse.jrgrover.com",
};

await matrixClient.startClient({ initialSyncLimit: 0 });

const forwards = [
    // test chat messenger <-> test chat signal
    ['!XQxntVMpeQjWMrJsWA:synapse.jrgrover.com', '!jCTDogYAFniNVlVfss:synapse.jrgrover.com'],
    // al dente games (messenger) <-> al dente games (signal)
    ['!XgaAMFmvcQWbtVUWIA:synapse.jrgrover.com', '!CWodsADoorzQLUjJro:synapse.jrgrover.com'],
    // crunchy games (messenger)<-> game-night-chat (discord)
    ['!ANbWczTjVKmmnvVkUi:synapse.jrgrover.com', '!ztLlIJJaQZYgrXwODw:synapse.jrgrover.com'],
    // trivia team (messenger) <-> thomas the tank engine (signal)
    ['!hHHTyTnyStnpZCApny:synapse.jrgrover.com', '!KkCzfyzTazkXiCYpUK:synapse.jrgrover.com'],
    // cock and ball (signal) <-> cock and ball (messenger)
    ['!OcRSWybMwMftGoBPCz:synapse.jrgrover.com', '!gsUijJkveRdeBWYqEj:synapse.jrgrover.com'],
    // ml (messenger) <-> mars-online (discord)
    ['!GTGNWoizAUjtJMTwOJ:synapse.jrgrover.com', '!GyRqqMMBVRXvUefhXe:synapse.jrgrover.com'],
];

const forwardingMap = new Map<string, string>();
forwards.forEach(([source, target]) => {
    forwardingMap.set(source, target);
    forwardingMap.set(target, source);
});

// const rooms = await matrixClient.getJoinedRooms();
// const roomMap = new Map<string, string>();
// matrixClient.on(RoomEvent.Name, (event) => {
//     // console.log(event.name, event.roomId);
//     roomMap.set(event.name, event.roomId);
//     if (roomMap.size === rooms.joined_rooms.length) {
//         console.log(JSON.stringify(Object.fromEntries(roomMap)));
//     }
// });

matrixClient.on(RoomEvent.Timeline, async (event, room) => {
    // console.log(event.event.room_id);
    if (event.getType() === sdk.EventType.RoomMessage) {
        // only filter to new messages by timestamp
        if (event.localTimestamp < Date.now() - 30000) {
            return;
        }
        // Ignore if sender is Smokestack Cat
        if (event.sender?.userId === '@smokestackcat:synapse.jrgrover.com') {
            return;
        }
        // Don't need to forward messenger -> signal for trivia chat
        if (event.getRoomId() === '!hHHTyTnyStnpZCApny:synapse.jrgrover.com') {
            return;
        }
        // If this is a signal chat with emma and message wasn't sent by howard (or anyone opting into forwarding)
        // don't forward to messenger
        const isSignalEmmaChat = event.event.room_id === '!KkCzfyzTazkXiCYpUK:synapse.jrgrover.com' ||
            event.event.room_id === '!OcRSWybMwMftGoBPCz:synapse.jrgrover.com' ||
            event.event.room_id === '!CWodsADoorzQLUjJro:synapse.jrgrover.com';
        if (isSignalEmmaChat && event.sender?.userId !== '@signal_c9769178-fc44-4541-b40e-4c9cda97f235:synapse.jrgrover.com') {
            return;
        }
        if (forwardingMap.has(event.event.room_id!)) {
            console.log(event.getContent());
            // Prepend the message with the sender's name
            if (event.getContent().body && typeof event.getContent().body === "string") {
                // Simple text case
                // TODO convert to rich text to bold the name because Grover wants that
                event.getContent().body = `${event.sender?.name}: ${event.getContent().body}`;
            }
            if (event.getContent().formatted_body && typeof event.getContent().formatted_body === "string") {
                // Rich text case
                event.getContent().formatted_body = `<b>${event.sender?.name}:</b> ${event.getContent().formatted_body}`;
            }
            const resp = await matrixClient.sendEvent<sdk.EventType.RoomMessage>(forwardingMap.get(event.event.room_id!)!, null, sdk.EventType.RoomMessage, event.getContent(), "");
            console.log(resp);
        }
    }
});

const server = http.createServer((req: any, res: any) => {
  res.writeHead(200, { 'Content-Type': 'text/plain' });
  res.end('Hello World\n');
});
server.listen(process.env.PORT);