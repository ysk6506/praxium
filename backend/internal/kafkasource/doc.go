// Package kafkasource reads the topics of a message broker into the stream of the server (ADR-0231). A source of the adapter kafka has no run: this
// package keeps one consumer for each such source that is not disabled, reads the messages with a consumer group, turns each into the change of one record
// (a JSON object) and hands them, in batches, to the stream buffer through a Sink, which is the same entrance the HTTP route of the changes has (ADR-0227). The
// position of the group is committed to the broker only after the Sink has answered, so a message is kept in the database before the broker is told it is
// done; a crash between the two reads the batch again, and the event ids (topic, partition, offset) make the second copy a duplicate.
//
// The connections are the dial of adapter.egress (BrokerDial): the policy judges every address, TLS is always on and verified, and only the brokers the
// definition lists are dialed. The secrets (the credential of SASL, the CA of the brokers) come through the opening port and are held only while the
// client is made; nothing here writes one to a log, a status or an error, and the errors that leave this package are codes.
//
// It imports the client library franz-go and nothing of the network itself.
package kafkasource
