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
    "!WMSmCfPqsLoLdkwdRZ:synapse.jrgrover.com": "Terraforming Mars? I hardly know hars",
    "!RTHYPqwQvnacsvGXyV:synapse.jrgrover.com": "Discord",
    "!xXIyqkWYUgwBaXKssz:synapse.jrgrover.com": "Signal bridge bot",
    "!ByIgyZxTnjpGjuIkaI:synapse.jrgrover.com": "Meta messenger bridge bot",
    "!PYnOJhnCMrWGsLfobW:synapse.jrgrover.com": "Text Channels",
    "!OcRSWybMwMftGoBPCz:synapse.jrgrover.com": "Cock & Ball Smashers 🏸🥒",
    "!XQxntVMpeQjWMrJsWA:synapse.jrgrover.com": "test chat messenger",
    "!vBCknRGMtwTxThxKbS:synapse.jrgrover.com": "Signal (+12066598742)",
    "!zOPOGFkSTMEnETIOCX:synapse.jrgrover.com": "Facebook Messenger (Smokestack Cat)",
    "!jCTDogYAFniNVlVfss:synapse.jrgrover.com": "test chat signal",
    "!CCUpKgkLojPlljqlXq:synapse.jrgrover.com": "Discord bridge bot",
    "!ztLlIJJaQZYgrXwODw:synapse.jrgrover.com": "#game-night-chat",
    "!gsUijJkveRdeBWYqEj:synapse.jrgrover.com": "Cock & Ball Smashers",
    "!zmZIOfUnkEPMlzdhfp:synapse.jrgrover.com": "Voice Channels",
    "!CWodsADoorzQLUjJro:synapse.jrgrover.com": "al dente Board Games Committee",
    "!KkCzfyzTazkXiCYpUK:synapse.jrgrover.com": "Thomas the Twisted Tea Engine",
    "!GyRqqMMBVRXvUefhXe:synapse.jrgrover.com": "#mars-online",
    "!GTGNWoizAUjtJMTwOJ:synapse.jrgrover.com": "ml",
    "!XgaAMFmvcQWbtVUWIA:synapse.jrgrover.com": "al dente games",
    "!hHHTyTnyStnpZCApny:synapse.jrgrover.com": "Trivia Team",
    "!ANbWczTjVKmmnvVkUi:synapse.jrgrover.com": "crunchy games",
};

const sourceNames = {
    "!WMSmCfPqsLoLdkwdRZ:synapse.jrgrover.com": "Discord",
    "!RTHYPqwQvnacsvGXyV:synapse.jrgrover.com": "Discord",
    "!xXIyqkWYUgwBaXKssz:synapse.jrgrover.com": "Signal",
    "!ByIgyZxTnjpGjuIkaI:synapse.jrgrover.com": "Messenger",
    "!PYnOJhnCMrWGsLfobW:synapse.jrgrover.com": "Discord",
    "!OcRSWybMwMftGoBPCz:synapse.jrgrover.com": "Signal",
    "!XQxntVMpeQjWMrJsWA:synapse.jrgrover.com": "Messenger",
    "!vBCknRGMtwTxThxKbS:synapse.jrgrover.com": "Signal",
    "!zOPOGFkSTMEnETIOCX:synapse.jrgrover.com": "Messenger",
    "!jCTDogYAFniNVlVfss:synapse.jrgrover.com": "Signal",
    "!CCUpKgkLojPlljqlXq:synapse.jrgrover.com": "Discord",
    "!ztLlIJJaQZYgrXwODw:synapse.jrgrover.com": "Discord",
    "!gsUijJkveRdeBWYqEj:synapse.jrgrover.com": "Messenger",
    "!zmZIOfUnkEPMlzdhfp:synapse.jrgrover.com": "Discord",
    "!CWodsADoorzQLUjJro:synapse.jrgrover.com": "Signal",
    "!KkCzfyzTazkXiCYpUK:synapse.jrgrover.com": "Signal",
    "!GyRqqMMBVRXvUefhXe:synapse.jrgrover.com": "Discord",
    "!GTGNWoizAUjtJMTwOJ:synapse.jrgrover.com": "Messenger",
    "!XgaAMFmvcQWbtVUWIA:synapse.jrgrover.com": "Messenger",
    "!hHHTyTnyStnpZCApny:synapse.jrgrover.com": "Messenger",
    "!ANbWczTjVKmmnvVkUi:synapse.jrgrover.com": "Messenger",
}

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
//     roomMap.set(event.roomId, event.name);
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
        const isHowardMessage = event.sender?.userId === '@signal_c9769178-fc44-4541-b40e-4c9cda97f235:synapse.jrgrover.com';
        const isSignalEmmaChat = event.event.room_id === '!KkCzfyzTazkXiCYpUK:synapse.jrgrover.com' ||
            event.event.room_id === '!OcRSWybMwMftGoBPCz:synapse.jrgrover.com' ||
            event.event.room_id === '!CWodsADoorzQLUjJro:synapse.jrgrover.com';
        // Only forward Howard messages for trivia signal -> messenger
        if (event.getRoomId() === '!KkCzfyzTazkXiCYpUK:synapse.jrgrover.com' && !isHowardMessage) {
            return;
        }
        if (forwardingMap.has(event.event.room_id!)) {
            console.log(event.getContent());
            // Prepend the message with the sender's name
            const source = sourceNames[event.event.room_id! as keyof typeof sourceNames];
            const nameWithSource = `${event.sender?.name}${source ? ` (${source})` : ''}`;
            if (event.getContent().formatted_body && typeof event.getContent().formatted_body === "string") {
                // Rich text case
                event.getContent().formatted_body = `<b>${nameWithSource}:</b> ${event.getContent().formatted_body}`;
            } else if (event.getContent().body && typeof event.getContent().body === "string") {
                // Simple text case
                event.getContent().body = `${nameWithSource}: ${event.getContent().body}`;
                // TODO convert to rich text to bold the name because Grover wants that
                event.getContent().formatted_body = `<b>${nameWithSource}:</b> ${event.getContent().body}`;
            }
            if (isSignalEmmaChat && !isHowardMessage) {
                // Redact messages in Emma chats
                event.getContent().body = `${nameWithSource} sent a message.`;
                event.getContent().formatted_body = `${nameWithSource} sent a message.`;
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